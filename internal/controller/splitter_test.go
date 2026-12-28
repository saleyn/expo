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
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	splitA = "experiment-dyn-split-a"
	splitB = "experiment-dyn-split-b"
	splitC = "experiment-dyn-split-c"

	trafficReady = "TrafficReady"
)

// sharedHost drives several experiments on one host with the nginx backend.
// The fake client rejects a second canary Ingress for a host, as the admission
// webhook of ingress-nginx does, and gives Services a cluster IP.
type sharedHost struct {
	*safetyFixture
}

func newSharedHost(t *testing.T, exps ...*experimentalv1.Experiment) *sharedHost {
	t.Helper()
	funcs := interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if svc, ok := obj.(*corev1.Service); ok && svc.Spec.ClusterIP == "" {
				svc.Spec.ClusterIP = "10.0.0.1"
			}
			return nil
		},
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if err := c.Apply(ctx, obj, opts...); err != nil {
				return err
			}
			if names := canaries(t, c); len(names) > 1 {
				t.Errorf("canary Ingresses %v exist at once; ingress-nginx rejects the second", names)
			}
			return nil
		},
	}
	objs := []client.Object{productionIngressFor(testNamespace, statusHost, "/")}
	for i, exp := range exps {
		exp.CreationTimestamp = metav1.NewTime(time.Now().Add(time.Duration(i-len(exps)) * time.Minute))
		objs = append(objs, readyWorkload(exp))
		if i > 0 {
			objs = append(objs, exp)
		}
	}
	return &sharedHost{newSafetyFixture(t, TrafficBackendNginx, exps[0], funcs, objs...)}
}

// canaries returns the names of the canary Ingresses for statusHost.
func canaries(t *testing.T, c client.Client) []string {
	t.Helper()
	list := &networkingv1.IngressList{}
	if err := c.List(context.Background(), list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, ing := range list.Items {
		if ing.Annotations[annotationCanary] == labelValueTrue && ing.Spec.Rules[0].Host == statusHost {
			names = append(names, ing.Name)
		}
	}
	return names
}

// wantCanary checks that name is the only canary Ingress and has weight.
func (h *sharedHost) wantCanary(when, name, weight string) *networkingv1.Ingress {
	h.t.Helper()
	if got := canaries(h.t, h.c); !slices.Equal(got, []string{name}) {
		h.t.Fatalf("%s: canary Ingresses = %v, want only %s", when, got, name)
	}
	ing := &networkingv1.Ingress{}
	if err := h.c.Get(context.Background(), client.ObjectKey{Name: name, Namespace: testNamespace}, ing); err != nil {
		h.t.Fatal(err)
	}
	if got := ing.Annotations[annotationCanaryWeight]; got != weight {
		h.t.Errorf("%s: canary weight = %s, want %s", when, got, weight)
	}
	return ing
}

// try reconciles the named experiment and returns its stored state. A pass that
// waits returns an error, which the status explains, so the error is dropped.
func (h *sharedHost) try(name string) *experimentalv1.Experiment {
	h.t.Helper()
	key := client.ObjectKey{Name: name, Namespace: testNamespace}
	_, _ = h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	exp := &experimentalv1.Experiment{}
	if err := h.c.Get(context.Background(), key, exp); err != nil {
		h.t.Fatal(err)
	}
	return exp
}

// wantReason checks the TrafficRouted reason of an experiment after a pass.
func (h *sharedHost) wantReason(when, name, reason string) *experimentalv1.Experiment {
	h.t.Helper()
	exp := h.try(name)
	if got := trafficCondition(exp); got.Reason != reason {
		h.t.Errorf("%s: %s has reason %s (%s), want %s", when, name, got.Reason, got.Message, reason)
	}
	return exp
}

func (h *sharedHost) splitter() *appsv1.Deployment {
	h.t.Helper()
	dep := &appsv1.Deployment{}
	key := client.ObjectKey{Name: splitterNameFor(statusHost), Namespace: testNamespace}
	if err := h.c.Get(context.Background(), key, dep); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		h.t.Fatal(err)
	}
	return dep
}

func (h *sharedHost) setSplitterReady(ready int32) {
	h.t.Helper()
	dep := h.splitter()
	if dep == nil {
		h.t.Fatal("there is no splitter")
	}
	dep.Status.ReadyReplicas = ready
	if err := h.c.Status().Update(context.Background(), dep); err != nil {
		h.t.Fatal(err)
	}
}

// share puts every named experiment on a ready splitter.
func (h *sharedHost) share(names ...string) {
	h.t.Helper()
	for _, name := range names {
		h.try(name)
	}
	h.setSplitterReady(2)
	for _, name := range names {
		h.wantReason("with a ready splitter", name, trafficReady)
	}
}

func (h *sharedHost) change(name string, mutate func(*experimentalv1.Experiment)) {
	h.t.Helper()
	exp := &experimentalv1.Experiment{}
	if err := h.c.Get(context.Background(), client.ObjectKey{Name: name, Namespace: testNamespace}, exp); err != nil {
		h.t.Fatal(err)
	}
	mutate(exp)
	exp.Generation++ // As the API server does.
	if err := h.c.Update(context.Background(), exp); err != nil {
		h.t.Fatal(err)
	}
}

// TestSharedHostLifecycle follows a host from one experiment to two and back.
func TestSharedHostLifecycle(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10)
	h := newSharedHost(t, a, b)
	directA, directB, shared := ingressNameFor(a), ingressNameFor(b), splitterNameFor(statusHost)

	h.wantReason("alone", splitA, trafficReady)
	h.wantCanary("alone", directA, "5")
	if h.splitter() != nil {
		t.Fatal("a host with one experiment has a splitter")
	}

	// B waits while the splitter starts, however often either is reconciled,
	// and A keeps its traffic.
	for range 3 {
		got := h.wantReason("while the splitter starts", splitB, reasonSplitterNotReady)
		if got.Status.Phase != experimentalv1.PhasePending || !strings.Contains(got.Status.Message, splitA) {
			t.Errorf("phase %s, message %q; want Pending with the experiment that has traffic",
				got.Status.Phase, got.Status.Message)
		}
		h.wantReason("while the splitter starts", splitA, trafficReady)
		h.wantCanary("while the splitter starts", directA, "5")
		if got := splitterMembers(h.splitter()); !slices.Equal(got, []string{splitA, splitB}) {
			t.Fatalf("members = %v, want both", got)
		}
	}

	h.setSplitterReady(1)
	if got := h.wantReason("ready", splitB, trafficReady); got.Status.TrafficServing != servingTenPercent {
		t.Errorf("trafficServing = %q, want 10%%", got.Status.TrafficServing)
	}
	h.wantReason("ready", splitA, trafficReady)
	ing := h.wantCanary("ready", shared, "15")
	if got := ing.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name; got != shared {
		t.Errorf("the canary targets %s, want the splitter %s", got, shared)
	}

	// Without a ready pod, one experiment is routed directly.
	h.setSplitterReady(0)
	h.wantReason("splitter down", splitB, reasonSplitterNotReady)
	h.wantCanary("splitter down", directA, "5")
	h.wantReason("splitter down", splitA, trafficReady)
	h.setSplitterReady(1)
	h.wantReason("splitter back", splitB, trafficReady)
	h.wantCanary("splitter back", shared, "15")

	// A stops, and B gets its own canary back in the same pass.
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	h.try(splitA)
	h.wantCanary("after one stopped", directB, "10")
	for _, obj := range splitterKinds() {
		if h.exists(obj, shared) {
			t.Errorf("%T of the splitter is left", obj)
		}
	}
	h.wantReason("alone again", splitB, trafficReady)
	h.change(splitB, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	h.try(splitB)
	if got := canaries(t, h.c); len(got) != 0 {
		t.Errorf("canary Ingresses %v are left", got)
	}
}

// TestSharedHostLeaves checks each way an experiment leaves a host that stays
// shared, or comes to have no experiment.
func TestSharedHostLeaves(t *testing.T) {
	shared := splitterNameFor(statusHost)
	for name, leave := range map[string]func(*sharedHost){
		"moves to another host": func(h *sharedHost) {
			h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Host = new("moved.example.com") })
		},
		"changes to mode none": func(h *sharedHost) {
			h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Traffic = experimentalv1.TrafficModeNone })
		},
		"is deleted": func(h *sharedHost) {
			if err := h.c.Delete(context.Background(), h.stored()); err != nil {
				h.t.Fatal(err)
			}
		},
		"loses its pods": func(h *sharedHost) { h.setReady(0) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newSharedHost(t, splitExperiment(splitA, statusHost, 4), splitExperiment(splitB, statusHost, 6),
				splitExperiment(splitC, statusHost, 10))
			h.share(splitA, splitB, splitC)
			h.wantCanary("shared", shared, "20")
			leave(h)
			err := h.pass()
			if _, waits := errors.AsType[*trafficConfigError](err); err != nil && !waits {
				t.Fatal(err)
			}
			if got := splitterMembers(h.splitter()); !slices.Equal(got, []string{splitB, splitC}) {
				t.Errorf("members = %v, want the two that remain", got)
			}
			ing := &networkingv1.Ingress{}
			if err := h.c.Get(context.Background(), client.ObjectKey{Name: shared, Namespace: testNamespace}, ing); err != nil {
				t.Fatal(err)
			}
			if got := ing.Annotations[annotationCanaryWeight]; got != "16" {
				t.Errorf("shared weight = %s, want 16", got)
			}
		})
	}
}

// TestOrphanedSplitterIsRemoved checks that a splitter whose experiments were
// all deleted goes when the watch reconciles the names it lists.
func TestOrphanedSplitterIsRemoved(t *testing.T) {
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	h.share(splitA, splitB)
	for _, name := range []string{splitA, splitB} {
		h.change(name, func(e *experimentalv1.Experiment) { e.Finalizers = nil })
		exp := splitExperiment(name, statusHost, 5)
		if err := h.c.Delete(context.Background(), exp); err != nil {
			t.Fatal(err)
		}
	}
	reqs := experimentsForSplitter(context.Background(), h.splitter())
	if len(reqs) != 2 {
		t.Fatalf("the splitter maps to %v, want both experiments", reqs)
	}
	if _, err := h.r.Reconcile(context.Background(), reqs[0]); err != nil {
		t.Fatal(err)
	}
	if h.splitter() != nil || len(canaries(t, h.c)) != 0 {
		t.Error("the splitter outlives its experiments")
	}
	if got := experimentsForSplitter(context.Background(), &appsv1.Deployment{}); got != nil {
		t.Errorf("another Deployment maps to %v, want nothing", got)
	}
}

// TestSharedHostMatch checks that one experiment on a host can have a match,
// that a second is refused, and that it takes over when the first gives it up.
func TestSharedHostMatch(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10)
	a.Spec.Match = &experimentalv1.TrafficMatch{Header: &experimentalv1.HeaderMatch{Name: "X-Split", Value: "a"}}
	b.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new("beta")}
	h := newSharedHost(t, a, b)
	h.wantReason("alone", splitA, trafficReady)
	if got := h.wantReason("second match", splitB, reasonTrafficConfigError); !strings.Contains(got.Status.Message, splitA) {
		t.Errorf("message %q does not name the experiment that has the match", got.Status.Message)
	}
	h.wantCanary("second match", ingressNameFor(a), "5")

	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Match = nil })
	h.share(splitA, splitB)
	ing := h.wantCanary("shared", splitterNameFor(statusHost), "15")
	if ing.Annotations[annotationCanaryByCookie] != "beta" || ing.Annotations[annotationCanaryByHeader] != "" {
		t.Errorf("annotations = %v, want the match of the second experiment", ing.Annotations)
	}

	// A new match that A's own pass has not accepted does not count.
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Match = a.Spec.Match })
	h.wantReason("while A has an unchecked match", splitB, trafficReady)
	h.wantReason("while B has the match", splitA, reasonTrafficConfigError)
	h.wantCanary("after A was refused", ingressNameFor(b), "10")
}

// TestSharedHostRaisedShare checks that a raise over the budget is refused in
// the experiment's own pass, and that no other pass routes it before.
func TestSharedHostRaisedShare(t *testing.T) {
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	h.share(splitA, splitB)
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(15)) })
	h.wantReason("before A's pass", splitB, trafficReady)
	h.wantCanary("before A's pass", splitterNameFor(statusHost), "15")
	h.wantReason("over the budget", splitA, reasonHostBudgetExceeded)
	h.wantCanary("over the budget", ingressNameFor(splitExperiment(splitB, statusHost, 10)), "10")
}

// TestSharedHostZeroShare checks that an experiment at 0% needs no splitter.
func TestSharedHostZeroShare(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 0)
	h := newSharedHost(t, a, b)
	h.wantReason("alone", splitA, trafficReady)
	h.wantReason("at 0%", splitB, trafficReady)
	h.wantReason("at 0%", splitA, trafficReady)
	h.wantCanary("at 0%", ingressNameFor(a), "5")
	if h.splitter() != nil {
		t.Error("an experiment without traffic got a splitter")
	}
}

// TestSharedHostWithoutProductionIngress checks that experiments on a host
// that nothing serves settle, and do not create and delete the splitter in turn.
func TestSharedHostWithoutProductionIngress(t *testing.T) {
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	if err := h.c.Delete(context.Background(), productionIngressFor(testNamespace, statusHost, "/")); err != nil {
		t.Fatal(err)
	}
	h.try(splitA)
	h.try(splitB)
	h.setSplitterReady(1)
	uid := h.splitter().CreationTimestamp
	for range 3 {
		h.wantReason("unserved", splitA, reasonNoMatchingIngress)
		h.wantReason("unserved", splitB, reasonNoMatchingIngress)
		h.wantCanary("unserved", splitterNameFor(statusHost), "15")
	}
	if got := h.splitter(); got == nil || got.CreationTimestamp != uid || got.Status.ReadyReplicas != 1 {
		t.Error("the splitter was created again")
	}
}

// TestSplitterLeavesOthersObjectsAlone checks that an object with the
// splitter's name that is not a splitter's is neither changed nor deleted.
func TestSplitterLeavesOthersObjectsAlone(t *testing.T) {
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: splitterNameFor(statusHost), Namespace: testNamespace},
		Data: map[string]string{"mine": "kept"}}
	if err := h.c.Create(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	h.wantReason("alone", splitA, trafficReady)
	if _, err := h.r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKey{Name: splitB, Namespace: testNamespace}}); err == nil ||
		!strings.Contains(err.Error(), "is not the splitter") {
		t.Errorf("pass = %v, want a refusal to take the ConfigMap over", err)
	}
	got := &corev1.ConfigMap{}
	if err := h.c.Get(context.Background(), client.ObjectKeyFromObject(foreign), got); err != nil || got.Data["mine"] != "kept" {
		t.Errorf("the ConfigMap is %v (%v), want it unchanged", got.Data, err)
	}
}

// TestSweepSplitters checks that a change to the gateway backend removes
// splitters.
func TestSweepSplitters(t *testing.T) {
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	h.share(splitA, splitB)
	h.r.TrafficBackend = TrafficBackendGateway
	if err := h.r.sweepOtherBackend(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, obj := range splitterKinds() {
		if h.exists(obj, splitterNameFor(statusHost)) {
			t.Errorf("%T of the splitter is left", obj)
		}
	}
}

func TestSplitterConfig(t *testing.T) {
	backend := func(address string, share int32, match *experimentalv1.TrafficMatch) splitBackend {
		return splitBackend{hostShare: hostShare{share: share}, address: address, match: match}
	}
	for name, tc := range map[string]struct {
		backends []splitBackend
		want     []string
	}{
		"parts are shares of the sum": {
			[]splitBackend{backend("10.0.0.1", 5, nil), backend("10.0.0.2", 10, nil)},
			[]string{"33.33% expo_0;", "* expo_1;", "proxy_pass http://$expo_weighted;",
				"server 10.0.0.1:80;\n    server 10.0.0.2:80 backup;"},
		},
		"no part of 0%": {
			[]splitBackend{backend("10.0.0.1", 0, &experimentalv1.TrafficMatch{Cookie: new("a.b")}), backend("[fd00::1]", 3, nil)},
			[]string{"split_clients $request_id $expo_weighted {\n    * expo_1;", "server [fd00::1]:80;",
				`map $http_cookie $expo_by_cookie { default $expo_weighted; "~(^|;\\s*)a\\.b=always\\s*(;|$)" expo_0; }`},
		},
		"a header value cannot end its string": {
			[]splitBackend{backend("10.0.0.1", 1, &experimentalv1.TrafficMatch{
				Header: &experimentalv1.HeaderMatch{Name: "X-Exp", Value: `a" b; }\`}}), backend("10.0.0.2", 1, nil)},
			[]string{`map $http_x_exp $expo_by_header { default $expo_weighted; "~^a\" b; \\}\\\\$" expo_0; }`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := splitterConfig(tc.backends)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("the configuration lacks %q:\n%s", want, got)
				}
			}
		})
	}
}

// TestSharedHostKeepsTheRoutedExperiment checks that an experiment that has
// traffic keeps it while the splitter starts for an older one that joins.
func TestSharedHostKeepsTheRoutedExperiment(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10)
	h := newSharedHost(t, a, b)
	h.setReady(0)
	h.wantReason("without a pod", splitA, reasonWorkloadNotReady)
	h.wantReason("alone", splitB, trafficReady)
	h.setReady(1)
	for range 2 {
		h.wantReason("joining", splitA, reasonSplitterNotReady)
		h.wantReason("joining", splitB, trafficReady)
		h.wantCanary("joining", ingressNameFor(b), "10")
	}
}

// TestSharedHostSurvivesFailedCalls fails each API call in turn, in a pass that
// joins an experiment to a shared host and in one that takes it off. The pass
// must report the failure, and the next one must complete the change.
func TestSharedHostSurvivesFailedCalls(t *testing.T) {
	for _, backend := range []string{TrafficBackendNginx, TrafficBackendGateway} {
		for _, leave := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/leave=%t", backend, leave), func(t *testing.T) {
				t.Parallel()
				for n := 1; ; n++ {
					if n > 200 {
						t.Fatal("the pass does not end")
					}
					h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
					h.r.TrafficBackend = backend
					h.try(splitA)
					if leave {
						h.try(splitB)
					}
					if h.splitter() != nil {
						h.setSplitterReady(1)
						h.try(splitB)
						h.try(splitA)
					}
					if leave {
						h.change(splitB, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
					}

					failing := &failNth{Client: h.c, n: n}
					h.r.Client = failing
					_, err := h.r.Reconcile(context.Background(), ctrl.Request{
						NamespacedName: client.ObjectKey{Name: splitB, Namespace: testNamespace}})
					h.r.Client = h.c
					if failing.n > 0 {
						break // The pass made fewer than n calls.
					}
					var waits *trafficConfigError
					if err != nil && !errors.Is(err, errAPI) && !errors.As(err, &waits) {
						t.Errorf("call %d (%s): pass = %v, want the failed call", n, failing.what, err)
					}

					h.try(splitB)
					if h.splitter() != nil {
						h.setSplitterReady(1)
					}
					h.try(splitB)
					h.try(splitA)
					h.wantShares(fmt.Sprintf("after call %d (%s) failed", n, failing.what), backend, leave)
				}
			})
		}
	}
}

// wantShares checks the routing with A at 5% and, unless it left, B at 10%.
func (h *sharedHost) wantShares(when, backend string, left bool) {
	h.t.Helper()
	if backend == TrafficBackendGateway {
		want := []int32{85, 5, 10}
		if left {
			want = []int32{95, 5}
		}
		if got := h.weights(); !slices.Equal(got, want) {
			h.t.Errorf("%s: weights = %v, want %v", when, got, want)
		}
		return
	}
	if left {
		h.wantCanary(when, ingressNameFor(h.stored()), "5")
		return
	}
	h.wantCanary(when, splitterNameFor(statusHost), "15")
}

// failNth is a client whose nth call fails.
type failNth struct {
	client.Client
	n    int
	what string
}

func (f *failNth) fail(what string, obj any) error {
	f.n--
	if f.n != 0 {
		return nil
	}
	f.what = fmt.Sprintf("%s %T", what, obj)
	return errAPI
}

func (f *failNth) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := f.fail("get", obj); err != nil {
		return err
	}
	return f.Client.Get(ctx, key, obj, opts...)
}

func (f *failNth) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := f.fail("list", list); err != nil {
		return err
	}
	return f.Client.List(ctx, list, opts...)
}

func (f *failNth) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	if err := f.fail("apply", obj); err != nil {
		return err
	}
	return f.Client.Apply(ctx, obj, opts...)
}

func (f *failNth) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if err := f.fail("update", obj); err != nil {
		return err
	}
	return f.Client.Update(ctx, obj, opts...)
}

func (f *failNth) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if err := f.fail("delete", obj); err != nil {
		return err
	}
	return f.Client.Delete(ctx, obj, opts...)
}
