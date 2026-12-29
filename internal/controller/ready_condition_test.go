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
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func wantReady(t *testing.T, exp *experimentalv1.Experiment, status metav1.ConditionStatus) {
	t.Helper()
	cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionReady)
	if cond == nil || cond.Status != status {
		t.Fatalf("Ready = %+v, want %s", cond, status)
	}
}

// runPods reports every pod of the fixture's Deployment as ready and current, as
// the Deployment controller would. It first runs a pass, which creates the
// Deployment.
func (f *transitionFixture) runPods() {
	f.t.Helper()
	ctx := context.Background()
	_, _ = f.r.Reconcile(ctx, ctrl.Request{NamespacedName: f.key})
	dep := &appsv1.Deployment{}
	if err := f.c.Get(ctx, f.key, dep); err != nil {
		f.t.Fatal(err)
	}
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation,
		Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}
	if err := f.c.Status().Update(ctx, dep); err != nil {
		f.t.Fatal(err)
	}
}

func TestReadyFollowsRouteAcceptance(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	_, exp := f.reconcile(reasonParentNotAccepted)
	wantReady(t, exp, metav1.ConditionFalse)

	f.runPods()
	f.accept(metav1.ConditionTrue)
	_, exp = f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)

	f.accept(metav1.ConditionFalse)
	_, exp = f.reconcile(reasonParentNotAccepted)
	wantReady(t, exp, metav1.ConditionFalse)

	f.accept(metav1.ConditionTrue)
	_, exp = f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)
}

// TestReadyFalseWhenSpecBecomesInvalid covers the validation failures, which
// end the pass without an error.
func TestReadyFalseWhenSpecBecomesInvalid(t *testing.T) {
	experimentalv1.SetMaxTrafficPercent(50)
	t.Cleanup(func() { experimentalv1.SetMaxTrafficPercent(0) })
	f := newTransitionFixture(t, interceptor.Funcs{})
	f.runPods()
	f.accept(metav1.ConditionTrue)
	_, exp := f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)

	valid := exp.Spec.TrafficPercent
	exp.Spec.TrafficPercent = new(int32(90)) // Over the limit.
	if err := f.c.Update(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	_, exp = f.reconcile("")
	if !meta.IsStatusConditionFalse(exp.Status.Conditions, experimentalv1.ConditionSpecValid) {
		t.Fatal("SpecValid is not False for a traffic percent over the limit")
	}
	wantReady(t, exp, metav1.ConditionFalse)

	exp.Spec.TrafficPercent = valid
	if err := f.c.Update(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	_, exp = f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)
}

func TestReadyFalseWhenResourcesFail(t *testing.T) {
	errApply := errors.New("quota exceeded")
	fail := false
	f := newTransitionFixture(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if fail {
				return errApply
			}
			return c.Apply(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
			if fail {
				return errApply
			}
			return c.Patch(ctx, obj, p, opts...)
		},
	})
	f.runPods()
	f.accept(metav1.ConditionTrue)
	_, exp := f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)

	exp.Spec.Config = map[string]string{"KEY": "value"} // A ConfigMap to apply.
	if err := f.c.Update(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	fail = true
	if _, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: f.key}); !errors.Is(err, errApply) {
		t.Fatalf("Reconcile error = %v, want %v", err, errApply)
	}
	if err := f.c.Get(context.Background(), f.key, exp); err != nil {
		t.Fatal(err)
	}
	wantReady(t, exp, metav1.ConditionFalse)

	fail = false
	_, exp = f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: configMapNameFor(exp), Namespace: exp.Namespace},
		&corev1.ConfigMap{}); err != nil {
		t.Fatal(err)
	}
}

func TestPodHealth(t *testing.T) {
	deployment := func(generation int64, replicas *int32, status appsv1.DeploymentStatus) client.Object {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Generation: generation},
			Spec: appsv1.DeploymentSpec{Replicas: replicas}, Status: status}
	}
	statefulSet := func(generation int64, replicas *int32, status appsv1.StatefulSetStatus) client.Object {
		return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Generation: generation},
			Spec: appsv1.StatefulSetSpec{Replicas: replicas}, Status: status}
	}
	two, zero := new(int32(2)), new(int32(0))
	const incomplete = "Rollout is not complete"
	for _, tc := range []struct {
		name     string
		workload client.Object
		want     string // Start of the message; "" means healthy.
	}{
		{"Deployment missing", nil, "Waiting for the workload"},
		{"Deployment without pods", deployment(1, two, appsv1.DeploymentStatus{}), "0 of 2 pods"},
		{"Deployment with too few pods", deployment(1, two, appsv1.DeploymentStatus{ObservedGeneration: 1,
			Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 1}), "1 of 2 pods"},
		{"Deployment healthy", deployment(1, two, appsv1.DeploymentStatus{ObservedGeneration: 1,
			Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2}), ""},
		{"Deployment with default replicas", deployment(1, nil, appsv1.DeploymentStatus{ObservedGeneration: 1,
			Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}), ""},
		{"Deployment whose new pod crashes beside the old ones", deployment(2, two, appsv1.DeploymentStatus{
			ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 1, ReadyReplicas: 2}), incomplete},
		{"Deployment with one replica whose new pod crashes", deployment(2, nil, appsv1.DeploymentStatus{
			ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 1}), incomplete},
		{"Deployment spec not observed", deployment(2, two, appsv1.DeploymentStatus{ObservedGeneration: 1,
			Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2}), incomplete},
		{"Deployment scaled to zero", deployment(1, zero, appsv1.DeploymentStatus{ObservedGeneration: 1}), ""},
		{"StatefulSet with too few pods", statefulSet(1, two, appsv1.StatefulSetStatus{ObservedGeneration: 1,
			ReadyReplicas: 1, CurrentRevision: "a", UpdateRevision: "a"}), "1 of 2 pods"},
		{"StatefulSet healthy", statefulSet(1, two, appsv1.StatefulSetStatus{ObservedGeneration: 1,
			ReadyReplicas: 2, CurrentRevision: "a", UpdateRevision: "a"}), ""},
		{"StatefulSet mid-rollout", statefulSet(2, two, appsv1.StatefulSetStatus{ObservedGeneration: 2,
			ReadyReplicas: 2, CurrentRevision: "a", UpdateRevision: "b"}), incomplete},
		{"StatefulSet spec not observed", statefulSet(2, two, appsv1.StatefulSetStatus{ObservedGeneration: 1,
			ReadyReplicas: 2, CurrentRevision: "a", UpdateRevision: "a"}), incomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-health", statusHost, 10)
			if _, ok := tc.workload.(*appsv1.StatefulSet); ok {
				exp.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet
			}
			b := fake.NewClientBuilder().WithScheme(statusScheme(t))
			if tc.workload != nil {
				tc.workload.SetName(exp.Name)
				tc.workload.SetNamespace(exp.Namespace)
				b = b.WithObjects(tc.workload)
			}
			healthy, message := (&ExperimentReconciler{Client: b.Build()}).podHealth(context.Background(), exp)
			if healthy != (tc.want == "") || !strings.HasPrefix(message, tc.want) {
				t.Fatalf("podHealth = %v, %q; want message %q", healthy, message, tc.want)
			}
		})
	}
}

// TestReadyWaitsForPods checks that a split experiment with no ready pod
// waits: the phase is Pending, TrafficRouted is False with WorkloadNotReady,
// and Ready reads PodsNotReady with the counts. A ready pod routes it.
func TestReadyWaitsForPods(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	f.accept(metav1.ConditionTrue)
	ctx := context.Background()
	dep := &appsv1.Deployment{}
	if err := f.c.Get(ctx, f.key, dep); err != nil {
		t.Fatal(err)
	}
	dep.Status.ReadyReplicas = 0
	if err := f.c.Status().Update(ctx, dep); err != nil {
		t.Fatal(err)
	}
	_, exp := f.reconcile(reasonWorkloadNotReady)
	wantReady(t, exp, metav1.ConditionFalse)
	cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionReady)
	if cond.Reason != "PodsNotReady" || cond.Message != "0 of 1 pods are ready" {
		t.Fatalf("Ready = %s %q, want PodsNotReady with the counts", cond.Reason, cond.Message)
	}
	traffic := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if exp.Status.Phase != experimentalv1.PhasePending ||
		traffic == nil || traffic.Status != metav1.ConditionFalse || traffic.Reason != reasonWorkloadNotReady {
		t.Fatalf("status = %+v, want Pending and TrafficRouted False with %s", exp.Status, reasonWorkloadNotReady)
	}

	f.runPods()
	_, exp = f.reconcile("")
	wantReady(t, exp, metav1.ConditionTrue)
}
