/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License"); you may not use
this file except in compliance with the License. You may obtain a copy of the
License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software distributed
under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
CONDITIONS OF ANY KIND, either express or implied. See the License for the
specific language governing permissions and limitations under the License.
*/

package controller

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// passOf reconciles the named experiment and returns the result with its
// stored state.
func (f *safetyFixture) passOf(name string) (ctrl.Result, *experimentalv1.Experiment) {
	f.t.Helper()
	key := client.ObjectKey{Name: name, Namespace: testNamespace}
	res, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if err != nil {
		f.t.Fatal(err)
	}
	exp := &experimentalv1.Experiment{}
	if err := f.c.Get(context.Background(), key, exp); err != nil {
		f.t.Fatal(err)
	}
	return res, exp
}

// wantNotServing checks that the status reports no traffic and the given
// TrafficRouted reason.
func wantNotServing(t *testing.T, exp *experimentalv1.Experiment, reason string) {
	t.Helper()
	if exp.Status.TrafficServing != servingNothing {
		t.Errorf("trafficServing = %q, want 0%%", exp.Status.TrafficServing)
	}
	cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != reason {
		t.Errorf("TrafficRouted = %+v, want False with reason %s", cond, reason)
	}
}

func TestSpecErrorClearsServingStatusAndKeepsTTL(t *testing.T) {
	experimentalv1.SetMaxTrafficPercent(50)
	t.Cleanup(func() { experimentalv1.SetMaxTrafficPercent(0) })
	exp := splitExperiment("experiment-dyn-withdrawn", statusHost, 10)
	exp.CreationTimestamp = metav1.Now()
	exp.Spec.TTL = new("1h")
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	if _, got := f.passOf(exp.Name); got.Status.TrafficServing != servingTenPercent {
		t.Fatalf("trafficServing = %q before the spec error, want 10%%", got.Status.TrafficServing)
	}

	f.update(func(e *experimentalv1.Experiment) {
		e.Spec.TrafficPercent = new(int32(90)) // Over the limit.
	})
	res, got := f.passOf(exp.Name)
	wantNotServing(t, got, "SpecInvalid")
	if res.RequeueAfter <= 0 || res.RequeueAfter > time.Hour+time.Minute {
		t.Errorf("RequeueAfter = %v, want a check when the TTL ends", res.RequeueAfter)
	}
}

func TestMissingBaselineIsRechecked(t *testing.T) {
	selector := map[string]string{testLabelKey: "blip"}
	exp := splitExperiment("experiment-dyn-blip", statusHost, 10)
	exp.Spec.BaselineSelector = selector
	baseline := newBaselinePod("blip-0", selector)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, baseline, readyWorkload(exp))
	if _, got := f.passOf(exp.Name); got.Status.TrafficServing != servingTenPercent {
		t.Fatalf("trafficServing = %q with a baseline, want 10%%", got.Status.TrafficServing)
	}
	if err := f.c.Delete(context.Background(), baseline); err != nil {
		t.Fatal(err)
	}
	res, got := f.passOf(f.key.Name)
	if got.Status.Phase != experimentalv1.PhaseFailed || res.RequeueAfter != baselineRecheckInterval {
		t.Fatalf("phase %s, RequeueAfter %v; want Failed with a recheck", got.Status.Phase, res.RequeueAfter)
	}
	wantNotServing(t, got, "SpecInvalid")
	cond := meta.FindStatusCondition(got.Status.Conditions, experimentalv1.ConditionSpecValid)
	if cond == nil || cond.Reason != "BaselineSelectorError" {
		t.Errorf("SpecValid = %+v, want BaselineSelectorError", cond)
	}
	if weights := f.weights(); !slices.Equal(weights, []int32{1}) {
		t.Errorf("weights = %v, want the split withdrawn", weights)
	}
	if !f.exists(&appsv1.Deployment{}, f.key.Name) {
		t.Error("the workload was deleted")
	}

	back := newBaselinePod("blip-1", got.Spec.BaselineSelector)
	if err := f.c.Create(context.Background(), back); err != nil {
		t.Fatal(err)
	}
	if _, got = f.passOf(f.key.Name); got.Status.Phase == experimentalv1.PhaseFailed {
		t.Errorf("still Failed after the baseline came back: %s", got.Status.Message)
	}
}

func TestBaselineClaims(t *testing.T) {
	selector := map[string]string{testLabelKey: testBaselineApp}
	claim := func(readOnly bool) corev1.Volume {
		return corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-db-0", ReadOnly: readOnly}}}
	}
	for _, tc := range []struct {
		name            string
		readOnly, allow bool
		wantReason      string
	}{
		{"writable", false, false, "BaselineVolumeError"},
		{"read-only", true, false, "Valid"},
		{"writable, allowed", false, true, "Valid"},
	} {
		exp := splitExperiment("experiment-dyn-claims", statusHost, 10)
		exp.Spec.Traffic = experimentalv1.TrafficModeNone
		exp.Spec.BaselineSelector = selector
		pod := newBaselinePod("db-0", selector)
		pod.Spec.Volumes = []corev1.Volume{claim(tc.readOnly)}
		f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, pod)
		f.r.AllowBaselineClaims = tc.allow
		_, got := f.passOf(exp.Name)
		cond := meta.FindStatusCondition(got.Status.Conditions, experimentalv1.ConditionSpecValid)
		if cond == nil || cond.Reason != tc.wantReason {
			t.Errorf("%s: SpecValid = %+v, want reason %s", tc.name, cond, tc.wantReason)
		}
	}
}

func TestSanitizeDropsPodIdentity(t *testing.T) {
	pod := newBaselinePod("db-0", nil)
	pod.Spec.Hostname, pod.Spec.Subdomain = "db-0", "db"
	sanitizeBaselinePodSpec(&pod.Spec)
	if pod.Spec.Hostname != "" || pod.Spec.Subdomain != "" {
		t.Errorf("hostname %q, subdomain %q; want none", pod.Spec.Hostname, pod.Spec.Subdomain)
	}
}

func TestHoldsHostOver(t *testing.T) {
	at := func(name string, sec int64) *experimentalv1.Experiment {
		exp := splitExperiment(name, statusHost, 10)
		if sec > 0 {
			exp.CreationTimestamp = metav1.Unix(sec, 0)
		}
		return exp
	}
	for _, tc := range []struct {
		name       string
		other, exp *experimentalv1.Experiment
		want       bool
	}{
		{"older", at("z", 1), at("a", 2), true},
		{"newer", at("a", 2), at("z", 1), false},
		{"same second, name first", at("a", 1), at("b", 1), true},
		{"same second, name last", at("b", 1), at("a", 1), false},
		{"not stored yet", at("z", 1), at("a", 0), true},
	} {
		if got := holdsHostOver(tc.other, tc.exp); got != tc.want {
			t.Errorf("%s: holdsHostOver = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestHostConflictLeavesTheHolderRunning checks that a newcomer whose share
// would push its host over the budget is refused, does not disturb the running experiment, and takes the host
// once it is free.
func TestHostConflictLeavesTheHolderRunning(t *testing.T) {
	first := splitExperiment("experiment-dyn-z-first", statusHost, 10)
	first.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Minute))
	second := splitExperiment("experiment-dyn-a-second", statusHost, 20)
	second.CreationTimestamp = metav1.Now()
	second.Spec.TTL = new("1h")
	f := newSafetyFixture(t, TrafficBackendGateway, first, interceptor.Funcs{},
		second, readyWorkload(first), readyWorkload(second))

	f.passOf(first.Name)
	res, got := f.passOf(second.Name)
	if cond := meta.FindStatusCondition(got.Status.Conditions, experimentalv1.ConditionTrafficRouted); cond == nil ||
		cond.Reason != "HostBudgetExceeded" {
		t.Errorf("TrafficRouted of the newcomer = %+v, want HostBudgetExceeded", cond)
	}
	if res.RequeueAfter <= 0 {
		t.Error("the newcomer's TTL is no longer checked")
	}
	if _, holder := f.passOf(first.Name); holder.Status.Phase == experimentalv1.PhaseFailed ||
		holder.Status.TrafficServing != servingTenPercent {
		t.Errorf("holder status = %+v, want it still serving 10%%", holder.Status)
	}
	if w := f.weights(); !slices.Equal(w, []int32{90, 10}) {
		t.Errorf("weights = %v, want the holder's split", w)
	}

	reqs := f.r.experimentsForHost(context.Background(), first)
	if len(reqs) != 1 || reqs[0].Name != second.Name {
		t.Fatalf("experimentsForHost = %v, want the newcomer", reqs)
	}
	f.update(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	_, disabled := f.passOf(first.Name)
	if disabled.Status.TrafficServing != servingNothing {
		t.Errorf("trafficServing of the disabled experiment = %q, want 0%%", disabled.Status.TrafficServing)
	}
	f.passOf(second.Name)
	if w := f.weights(); !slices.Equal(w, []int32{80, 20}) {
		t.Errorf("weights = %v, want the newcomer's split on the freed host", w)
	}
}

// TestLostHostIsWithdrawn checks that a running experiment whose host an older
// one claims gives its split up.
func TestLostHostIsWithdrawn(t *testing.T) {
	older := splitExperiment("experiment-dyn-older", "other.example.com", 20)
	older.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Minute))
	exp := splitExperiment("experiment-dyn-newer", statusHost, 10)
	exp.CreationTimestamp = metav1.Now()
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, older, readyWorkload(exp))
	f.passOf(exp.Name)

	if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(older), older); err != nil {
		t.Fatal(err)
	}
	older.Spec.Host = new(statusHost)
	if err := f.c.Update(context.Background(), older); err != nil {
		t.Fatal(err)
	}
	_, got := f.passOf(exp.Name)
	wantNotServing(t, got, "HostBudgetExceeded")
	if w := f.weights(); !slices.Equal(w, []int32{1}) {
		t.Errorf("weights = %v, want no split", w)
	}
}

func TestHostPeerListErrors(t *testing.T) {
	exp := splitExperiment("experiment-dyn-peers", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*experimentalv1.ExperimentList); ok {
				return errAPI
			}
			return c.List(ctx, list, opts...)
		},
	}, readyWorkload(exp))
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want %v rather than no conflict", err, errAPI)
	}
	if reqs := f.r.experimentsForHost(context.Background(), exp); len(reqs) != 0 {
		t.Errorf("experimentsForHost = %v, want none", reqs)
	}
	if reqs := f.r.experimentsForHost(context.Background(), &corev1.Pod{}); reqs != nil {
		t.Errorf("experimentsForHost(Pod) = %v, want none", reqs)
	}
}

func TestConflictReturnsFailedCleanup(t *testing.T) {
	exp := splitExperiment("experiment-dyn-loser", statusHost, 10)
	exp.CreationTimestamp = metav1.Now()
	older := splitExperiment("experiment-dyn-holder", statusHost, 10)
	older.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Minute))
	f := newSafetyFixture(t, "", exp, interceptor.Funcs{}, older)
	f.r.Router = &recordingRouter{err: errAPI}
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want the cleanup error", err)
	}
}

// TestCanaryFollowsProductionIngress checks that the canary takes the class
// and paths of the Ingress it must be merged with.
func TestCanaryFollowsProductionIngress(t *testing.T) {
	prefix, exact := networkingv1.PathTypePrefix, networkingv1.PathTypeExact
	ingress := func(name, host string, class *string, annotations map[string]string,
		paths ...networkingv1.HTTPIngressPath) *networkingv1.Ingress {
		return &networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace, Annotations: annotations},
			Spec: networkingv1.IngressSpec{IngressClassName: class, Rules: []networkingv1.IngressRule{{
				Host:             host,
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: paths}},
			}}},
		}
	}
	path := func(p string, pt *networkingv1.PathType) networkingv1.HTTPIngressPath {
		return networkingv1.HTTPIngressPath{Path: p, PathType: pt}
	}
	legacy := map[string]string{annotationIngressClass: "public"}
	for _, tc := range []struct {
		name       string
		ingresses  []client.Object
		wantClass  *string
		wantLegacy string
		wantPaths  []string
	}{
		{name: "no production Ingress", wantPaths: []string{pathRootPrefix}},
		{name: "other host only", ingresses: []client.Object{
			ingress("prod", "other.example.com", new("nginx"), nil, path("/x", &prefix))}, wantPaths: []string{pathRootPrefix}},
		{name: "class and paths", ingresses: []client.Object{
			ingress("prod", statusHost, new("nginx"), nil, path("/api", &prefix), path("/login", &exact)),
			ingress("prod-more", statusHost, new("nginx"), nil, path("/api", &prefix), path("/v2", &prefix)),
			ingress("prod-other-class", statusHost, new("internal"), nil, path("/admin", &prefix)),
			ingress("a-canary", statusHost, new("nginx"), map[string]string{annotationCanary: labelValueTrue}, path("/c", &prefix)),
		}, wantClass: new("nginx"), wantPaths: []string{"/api Prefix", "/login Exact", "/v2 Prefix"}},
		{name: "legacy class annotation", ingresses: []client.Object{
			ingress("prod", statusHost, nil, legacy, path("/", &prefix))},
			wantLegacy: "public", wantPaths: []string{pathRootPrefix}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-canary", statusHost, 10)
			f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, append(tc.ingresses, readyWorkload(exp))...)
			if err := f.pass(); err != nil {
				t.Fatal(err)
			}
			got := &networkingv1.Ingress{}
			if !f.exists(got, ingressNameFor(exp)) {
				t.Fatal("no canary Ingress")
			}
			if class := got.Spec.IngressClassName; (class == nil) != (tc.wantClass == nil) ||
				(class != nil && *class != *tc.wantClass) {
				t.Errorf("ingressClassName = %v, want %v", class, tc.wantClass)
			}
			if legacy := got.Annotations[annotationIngressClass]; legacy != tc.wantLegacy {
				t.Errorf("class annotation = %q, want %q", legacy, tc.wantLegacy)
			}
			paths := make([]string, 0, len(tc.wantPaths))
			for _, p := range got.Spec.Rules[0].HTTP.Paths {
				paths = append(paths, p.Path+" "+string(*p.PathType))
				if p.Backend.Service.Name != serviceNameFor(exp) {
					t.Errorf("path %s goes to %s", p.Path, p.Backend.Service.Name)
				}
			}
			if !slices.Equal(paths, tc.wantPaths) {
				t.Errorf("paths = %v, want %v", paths, tc.wantPaths)
			}
		})
	}
}

// TestCanaryFollowsIngressChanges checks that a split experiment on nginx is
// rechecked, and that the recheck brings the canary in line with a production
// Ingress that appeared after it.
func TestCanaryFollowsIngressChanges(t *testing.T) {
	class, path := "shop-class", "/shop"
	exp := splitExperiment("experiment-dyn-follow", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, readyWorkload(exp))
	if res, _ := f.passOf(exp.Name); res.RequeueAfter != ingressRecheckInterval {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, ingressRecheckInterval)
	}

	prod := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "shop-ingress", Namespace: testNamespace},
		Spec: networkingv1.IngressSpec{IngressClassName: new(class), Rules: []networkingv1.IngressRule{{
			Host: statusHost,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: path, PathType: new(networkingv1.PathTypePrefix)}}}},
		}}},
	}
	if err := f.c.Create(context.Background(), prod); err != nil {
		t.Fatal(err)
	}
	f.passOf(exp.Name)
	got := &networkingv1.Ingress{}
	if !f.exists(got, ingressNameFor(exp)) {
		t.Fatal("no canary Ingress")
	}
	if c := got.Spec.IngressClassName; c == nil || *c != class {
		t.Errorf("ingressClassName = %v, want %s", c, class)
	}
	if paths := got.Spec.Rules[0].HTTP.Paths; len(paths) != 1 || paths[0].Path != path {
		t.Errorf("paths = %v, want %s", paths, path)
	}
}

func TestCanaryReturnsIngressListError(t *testing.T) {
	exp := splitExperiment("experiment-dyn-canary-list", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*networkingv1.IngressList); ok {
				return errAPI
			}
			return c.List(ctx, list, opts...)
		},
	}, readyWorkload(exp))
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want %v", err, errAPI)
	}
}
