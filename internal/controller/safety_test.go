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

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	otherCluster  = "west"
	baselineSA    = "payments"
	httpRouteKind = "HTTPRoute"
)

// safetyFixture reconciles one experiment next to an accepted production
// route and a Programmed Gateway on a fake client. Its workload starts with
// no ready pod.
type safetyFixture struct {
	t   *testing.T
	c   client.Client
	r   *ExperimentReconciler
	key client.ObjectKey
}

func newSafetyFixture(t *testing.T, backend string, exp *experimentalv1.Experiment,
	funcs interceptor.Funcs, objs ...client.Object) *safetyFixture {
	t.Helper()
	s := statusScheme(t)
	all := append([]client.Object{exp, prodRoute(statusRoute, statusHost, ""), gatewayFor(metav1.ConditionTrue)}, objs...)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(all...).
		WithStatusSubresource(append(workloadStatusKinds(), &experimentalv1.Experiment{}, &gatewayv1.HTTPRoute{})...).
		WithInterceptorFuncs(funcs).Build()
	return &safetyFixture{t: t, c: c, key: client.ObjectKeyFromObject(exp),
		r: &ExperimentReconciler{Client: c, Scheme: s, TrafficBackend: backend}}
}

func (f *safetyFixture) pass() error {
	f.t.Helper()
	_, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: f.key})
	return err
}

func (f *safetyFixture) stored() *experimentalv1.Experiment {
	f.t.Helper()
	exp := &experimentalv1.Experiment{}
	if err := f.c.Get(context.Background(), f.key, exp); err != nil {
		f.t.Fatal(err)
	}
	return exp
}

func (f *safetyFixture) update(mutate func(*experimentalv1.Experiment)) {
	f.t.Helper()
	exp := f.stored()
	mutate(exp)
	if err := f.c.Update(context.Background(), exp); err != nil {
		f.t.Fatal(err)
	}
}

// setReady reports ready pods for the Deployment that the reconciler created.
func (f *safetyFixture) setReady(ready int32) {
	f.t.Helper()
	dep := &appsv1.Deployment{}
	if err := f.c.Get(context.Background(), f.key, dep); err != nil {
		f.t.Fatal(err)
	}
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation,
		Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: ready}
	if err := f.c.Status().Update(context.Background(), dep); err != nil {
		f.t.Fatal(err)
	}
}

func (f *safetyFixture) weights() []int32 {
	f.t.Helper()
	return ruleWeights(storedRoute(f.t, f.c, statusRoute).Spec.Rules[0])
}

func (f *safetyFixture) exists(obj client.Object, name string) bool {
	f.t.Helper()
	err := f.c.Get(context.Background(), client.ObjectKey{Name: name, Namespace: testNamespace}, obj)
	if err != nil && !apierrors.IsNotFound(err) {
		f.t.Fatal(err)
	}
	return err == nil
}

func TestGatewaySplitWaitsForReadyPod(t *testing.T) {
	f := newSafetyFixture(t, TrafficBackendGateway, splitExperiment("experiment-dyn-pods", statusHost, 10),
		interceptor.Funcs{})

	if err := f.pass(); errorReason(err) != reasonWorkloadNotReady {
		t.Fatalf("first pass = %v, want reason %s", err, reasonWorkloadNotReady)
	}
	exp := f.stored()
	if exp.Status.Phase != experimentalv1.PhasePending {
		t.Errorf("phase = %s, want Pending while no pod is ready", exp.Status.Phase)
	}
	if ready := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionReady); ready == nil ||
		ready.Reason != "PodsNotReady" {
		t.Errorf("Ready = %+v, want PodsNotReady", ready)
	}
	if got := f.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("weights = %v, want only the production backend while no pod is ready", got)
	}

	f.setReady(1)
	if err := f.pass(); err != nil {
		t.Fatalf("pass with a ready pod = %v", err)
	}
	if got := f.weights(); !slices.Equal(got, []int32{90, 10}) {
		t.Errorf("weights = %v, want 90 and 10 once a pod is ready", got)
	}
	if f.stored().Status.Phase != experimentalv1.PhaseRunning {
		t.Errorf("phase = %s, want Running", f.stored().Status.Phase)
	}

	f.setReady(0)
	if err := f.pass(); errorReason(err) != reasonWorkloadNotReady {
		t.Fatalf("pass after the pods went = %v, want reason %s", err, reasonWorkloadNotReady)
	}
	if got := f.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("weights = %v, want the split removed when no pod is ready", got)
	}
}

func TestNginxCanaryWaitsForReadyPod(t *testing.T) {
	exp := splitExperiment("experiment-dyn-canary-pods", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{})
	canary := ingressNameFor(exp)

	if err := f.pass(); errorReason(err) != reasonWorkloadNotReady {
		t.Fatalf("first pass = %v, want reason %s", err, reasonWorkloadNotReady)
	}
	if f.exists(&networkingv1.Ingress{}, canary) {
		t.Error("the canary Ingress exists before a pod is ready")
	}
	f.setReady(1)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if !f.exists(&networkingv1.Ingress{}, canary) {
		t.Error("no canary Ingress once a pod is ready")
	}
	f.setReady(0)
	if err := f.pass(); errorReason(err) != reasonWorkloadNotReady {
		t.Fatalf("pass after the pods went = %v", err)
	}
	if f.exists(&networkingv1.Ingress{}, canary) {
		t.Error("the canary Ingress stays after the pods went")
	}
}

func TestFinalizerRestoresRouteBeforeDeletion(t *testing.T) {
	exp := splitExperiment("experiment-dyn-final", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if !controllerutil.ContainsFinalizer(f.stored(), routingFinalizer) {
		t.Fatal("a split experiment has no routing finalizer")
	}
	if got := f.weights(); !slices.Equal(got, []int32{90, 10}) {
		t.Fatalf("weights = %v, want the split", got)
	}

	if err := f.c.Delete(context.Background(), f.stored()); err != nil {
		t.Fatal(err)
	}
	if !f.exists(&experimentalv1.Experiment{}, f.key.Name) {
		t.Fatal("the experiment went before its routing was undone")
	}
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if got := f.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("weights = %v, want the route restored", got)
	}
	if f.exists(&experimentalv1.Experiment{}, f.key.Name) {
		t.Error("the experiment is still stored after its finalizer ran")
	}
}

func TestFinalizerKeepsExperimentWhenCleanupFails(t *testing.T) {
	exp := splitExperiment("experiment-dyn-final-fail", statusHost, 10)
	failing := false
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*gatewayv1.HTTPRoute); ok && failing {
				return errAPI
			}
			return c.Update(ctx, obj, opts...)
		},
	}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Delete(context.Background(), f.stored()); err != nil {
		t.Fatal(err)
	}
	failing = true
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the route write error", err)
	}
	if !controllerutil.ContainsFinalizer(f.stored(), routingFinalizer) {
		t.Error("the finalizer went although the route still carries the split")
	}
}

func TestOnlySplitExperimentsGetTheFinalizer(t *testing.T) {
	exp := splitExperiment("experiment-dyn-none", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if controllerutil.ContainsFinalizer(f.stored(), routingFinalizer) {
		t.Error("an experiment that routes nothing got the routing finalizer")
	}
	// A deleted experiment without the finalizer needs nothing from
	// finalize.
	if _, err := f.r.finalize(context.Background(), f.stored()); err != nil {
		t.Error(err)
	}
}

func TestSpecErrorWithdrawsSplit(t *testing.T) {
	exp := splitExperiment("experiment-dyn-policy", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	experimentalv1.SetAllowedImageRegistries([]string{"registry.example.com/team"})
	t.Cleanup(func() { experimentalv1.SetAllowedImageRegistries(nil) })
	f.update(func(e *experimentalv1.Experiment) { e.Spec.Image = new("evil.example.com/app:1") })

	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	stored := f.stored()
	if stored.Status.Phase != experimentalv1.PhaseFailed ||
		!meta.IsStatusConditionFalse(stored.Status.Conditions, experimentalv1.ConditionSpecValid) {
		t.Fatalf("status = %+v, want Failed with SpecValid False", stored.Status)
	}
	if cond := meta.FindStatusCondition(stored.Status.Conditions, experimentalv1.ConditionSpecValid); cond.Reason != "ImagePolicyError" {
		t.Errorf("SpecValid reason = %s, want ImagePolicyError", cond.Reason)
	}
	if got := f.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("weights = %v, want the split withdrawn", got)
	}
	if !f.exists(&appsv1.Deployment{}, f.key.Name) {
		t.Error("a workload outside the production pool was deleted")
	}
}

func TestTrafficLimitIsASpecError(t *testing.T) {
	experimentalv1.SetMaxTrafficPercent(5)
	t.Cleanup(func() { experimentalv1.SetMaxTrafficPercent(0) })
	f := newSafetyFixture(t, TrafficBackendGateway, splitExperiment("experiment-dyn-limit", statusHost, 10),
		interceptor.Funcs{})
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(f.stored().Status.Conditions, experimentalv1.ConditionSpecValid)
	if cond == nil || cond.Reason != "TrafficLimitError" {
		t.Fatalf("SpecValid = %+v, want TrafficLimitError", cond)
	}
}

func TestSpecErrorRemovesPooledWorkload(t *testing.T) {
	selector := map[string]string{testLabelKey: "pooled"}
	exp := splitExperiment("experiment-dyn-pooled", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeAll
	exp.Spec.BaselineSelector = selector
	baseline := newBaselinePod("pooled-0", selector)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, baseline)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if !f.exists(&appsv1.Deployment{}, f.key.Name) {
		t.Fatal("no workload for the all-mode experiment")
	}

	// The production pods go, so the experiment's pods would be all that
	// the production Service selects.
	if err := f.c.Delete(context.Background(), baseline); err != nil {
		t.Fatal(err)
	}
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(f.stored().Status.Conditions, experimentalv1.ConditionSpecValid)
	if cond == nil || cond.Reason != "BaselineSelectorError" {
		t.Fatalf("SpecValid = %+v, want BaselineSelectorError", cond)
	}
	if f.exists(&appsv1.Deployment{}, f.key.Name) {
		t.Error("the workload in the production pool was kept")
	}
}

func TestBaselineListErrorKeepsExperimentRunning(t *testing.T) {
	exp := splitExperiment("experiment-dyn-list", statusHost, 10)
	exp.Spec.BaselineSelector = map[string]string{testLabelKey: "listed"}
	failing := false
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.PodList); ok && failing {
				return errAPI
			}
			return c.List(ctx, list, opts...)
		},
	}, newBaselinePod("listed-0", exp.Spec.BaselineSelector), readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	failing = true
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the list error returned for a retry", err)
	}
	if meta.IsStatusConditionFalse(f.stored().Status.Conditions, experimentalv1.ConditionSpecValid) {
		t.Error("a failed list was reported as a spec error")
	}
	if got := f.weights(); !slices.Equal(got, []int32{90, 10}) {
		t.Errorf("weights = %v, want the split kept", got)
	}
}

func TestUntargetedExperimentIsRemoved(t *testing.T) {
	t.Setenv("CLUSTER_NAME", "east")
	exp := splitExperiment("experiment-dyn-moved", statusHost, 10)
	exp.Spec.TargetClusters = []string{"east"}
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if !f.exists(&networkingv1.Ingress{}, ingressNameFor(exp)) {
		t.Fatal("no canary on the targeted cluster")
	}
	f.update(func(e *experimentalv1.Experiment) { e.Spec.TargetClusters = []string{otherCluster} })
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		obj  client.Object
		name string
	}{
		{&networkingv1.Ingress{}, ingressNameFor(exp)},
		{&corev1.Service{}, serviceNameFor(exp)},
		{&appsv1.Deployment{}, exp.Name},
	} {
		if f.exists(check.obj, check.name) {
			t.Errorf("%T %s is left on a cluster the experiment no longer targets", check.obj, check.name)
		}
	}
}

func TestClusterNameReadErrorIsNotAnotherCluster(t *testing.T) {
	t.Setenv("CLUSTER_NAME", "")
	c := failureClient(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == clusterInfoConfigMap {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}
	exp := splitExperiment("experiment-dyn-name", statusHost, 10)
	exp.Spec.TargetClusters = []string{"east"}
	if skip, err := r.validateTargetCluster(context.Background(), exp); !errors.Is(err, errAPI) || skip {
		t.Errorf("validateTargetCluster = %v, %v; want the read error and no skip", skip, err)
	}
	if got := getClusterName(context.Background(), c); got != defaultClusterName {
		t.Errorf("getClusterName = %q, want the default", got)
	}
	missing := failureClient(t, interceptor.Funcs{})
	if name, err := clusterNameOf(context.Background(), missing); err != nil || name != defaultClusterName {
		t.Errorf("clusterNameOf without the ConfigMap = %q, %v; want the default", name, err)
	}
}

func TestSweepRemovesCanaryIngressesUnderGateway(t *testing.T) {
	exp := splitExperiment("experiment-dyn-swept", statusHost, 10)
	exp.UID = "swept"
	controlled := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{
		Name: ingressNameFor(exp), Namespace: testNamespace, Labels: ownedLabels(exp),
	}}
	if err := controllerutil.SetControllerReference(exp, controlled, statusScheme(t)); err != nil {
		t.Fatal(err)
	}
	synced := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{
		Name: "experiment-syn-x-canary", Namespace: testNamespace, Labels: ownedLabels(exp),
	}}
	c := failureClient(t, interceptor.Funcs{}, controlled, synced)
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendGateway}
	if err := r.runSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(controlled), &networkingv1.Ingress{}); !apierrors.IsNotFound(err) {
		t.Errorf("the experiment's canary Ingress is left under the gateway backend: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(synced), &networkingv1.Ingress{}); err != nil {
		t.Errorf("a canary Ingress no Experiment controls was touched: %v", err)
	}
}

func TestSweepRestoresRoutesUnderNginx(t *testing.T) {
	ctx := context.Background()
	exp := groupedExperiment("experiment-dyn-left", statusHost)
	c := failureClient(t, interceptor.Funcs{}, append(groupRoutes(), readyWorkload(exp))...)
	if err := gatewayReconciler(c).trafficRouter().ReconcileSplit(ctx, exp); err != nil {
		t.Fatal(err)
	}
	if !weightedBy(storedRoute(t, c, "old-edge"), exp) || !hasTagRules(storedRoute(t, c, "old-internal"), exp) {
		t.Fatal("the gateway router did not change the routes")
	}

	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendNginx}
	if err := r.sweepOtherBackend(ctx); err != nil {
		t.Fatal(err)
	}
	if weightedBy(storedRoute(t, c, "old-edge"), exp) || hasTagRules(storedRoute(t, c, "old-internal"), exp) {
		t.Error("the routes still carry the experiment after the nginx sweep")
	}
}

func TestSweepWithoutHTTPRouteKind(t *testing.T) {
	c := failureClient(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: gatewayv1.GroupName, Kind: httpRouteKind}}
		},
	})
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendNginx}
	if err := r.sweepOtherBackend(context.Background()); err != nil {
		t.Errorf("sweep without the HTTPRoute kind = %v, want nil", err)
	}

	broken := failureClient(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return errAPI },
	})
	for _, backend := range []string{TrafficBackendNginx, TrafficBackendGateway} {
		r := &ExperimentReconciler{Client: broken, Scheme: broken.Scheme(), TrafficBackend: backend}
		if err := r.sweepOtherBackend(context.Background()); !errors.Is(err, errAPI) {
			t.Errorf("%s sweep = %v, want the list error", backend, err)
		}
	}
	// A stopped manager ends the retries.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = &ExperimentReconciler{Client: broken, Scheme: broken.Scheme(), TrafficBackend: TrafficBackendNginx}
	if err := r.runSweep(ctx); err != nil {
		t.Errorf("runSweep after cancel = %v", err)
	}
}

func TestSplitExperimentsOn(t *testing.T) {
	route := prodRoute("named", statusHost, "")
	route.Annotations = map[string]string{annotationSplit: `{"experiment":"experiment-dyn-a"}`}
	for _, name := range []string{"expo-experiment-dyn-b-0", "expo-experiment-dyn-c-12", "expo-x", "expo--1", "other-0", "expo-d-1a"} {
		route.Spec.Rules = append(route.Spec.Rules, gatewayv1.HTTPRouteRule{Name: new(gatewayv1.SectionName(name))})
	}
	got := splitExperimentsOn(route)
	want := []string{"experiment-dyn-a", "experiment-dyn-b", "experiment-dyn-c"}
	if !slices.Equal(got, want) {
		t.Errorf("splitExperimentsOn = %v, want %v", got, want)
	}
}

func TestDropBaselineServiceAccount(t *testing.T) {
	exp := splitExperiment("experiment-dyn-sa", statusHost, 10)
	exp.Spec.BaselineSelector = map[string]string{testLabelKey: "sa"}
	pod := newBaselinePod("sa-0", exp.Spec.BaselineSelector)
	pod.Spec.ServiceAccountName = baselineSA
	pod.Spec.DeprecatedServiceAccount = baselineSA

	for _, drop := range []bool{false, true} {
		r := &ExperimentReconciler{DropBaselineServiceAccount: drop}
		spec, err := r.getPodTemplateFromBaseline(context.Background(), exp, []corev1.Pod{*pod})
		if err != nil {
			t.Fatal(err)
		}
		if drop && (spec.ServiceAccountName != "" || spec.DeprecatedServiceAccount != "" ||
			spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken) {
			t.Errorf("dropped spec = %q, automount %v; want the default account with no token",
				spec.ServiceAccountName, spec.AutomountServiceAccountToken)
		}
		if !drop && spec.ServiceAccountName != baselineSA {
			t.Errorf("kept spec runs as %q, want the baseline's account", spec.ServiceAccountName)
		}
	}
}
