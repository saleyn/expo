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
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// storedRoute returns the experiment's production route as stored.
func (f *transitionFixture) storedRoute() *gatewayv1.HTTPRoute {
	f.t.Helper()
	route := &gatewayv1.HTTPRoute{}
	key := client.ObjectKey{Name: statusRoute, Namespace: testNamespace}
	if err := f.c.Get(context.Background(), key, route); err != nil {
		f.t.Fatal(err)
	}
	return route
}

// wantWeights checks the weights of the production route's rule.
func (f *transitionFixture) wantWeights(want []int32) {
	f.t.Helper()
	if got := ruleWeights(f.storedRoute().Spec.Rules[0]); !slices.Equal(got, want) {
		f.t.Fatalf("weights = %v, want %v", got, want)
	}
}

// TestUnacceptedRouteIsNotWritten checks that no write reaches a route that no
// parent accepts, so the split waits for acceptance without touching the route.
func TestUnacceptedRouteIsNotWritten(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	before := f.storedRoute().ResourceVersion
	f.reconcile(reasonParentNotAccepted)
	if after := f.storedRoute().ResourceVersion; after != before {
		t.Fatalf("route resourceVersion changed from %s to %s while no parent accepted it",
			before, after)
	}
}

// TestSplitFollowsAcceptanceUpAndDown checks that the weights appear when a
// parent accepts the route, and that they are removed again when the parent
// withdraws acceptance.
func TestSplitFollowsAcceptanceUpAndDown(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})

	f.reconcile(reasonParentNotAccepted)
	f.wantWeights([]int32{1})

	f.accept(metav1.ConditionTrue)
	_, exp := f.reconcile("")
	f.wantWeights([]int32{90, 10})
	if exp.Status.Phase != experimentalv1.PhaseRunning {
		t.Fatalf("phase = %q after acceptance, want %q", exp.Status.Phase, experimentalv1.PhaseRunning)
	}

	f.accept(metav1.ConditionFalse)
	_, exp = f.reconcile(reasonParentNotAccepted)
	f.wantWeights([]int32{1})
	if readSplitRecord(f.storedRoute()) != nil {
		t.Fatal("the split record stayed on a route that no parent accepts")
	}
	if exp.Status.Phase != experimentalv1.PhasePending {
		t.Fatalf("phase = %q after withdrawal, want %q", exp.Status.Phase, experimentalv1.PhasePending)
	}

	f.accept(metav1.ConditionTrue)
	f.reconcile("")
	f.wantWeights([]int32{90, 10})
}

// TestGroupedSplitHoldsInternalRouteBack checks that a grouped experiment
// writes neither the edge weights nor the internal route's tag rules until the
// edge route's parent accepts it, and that withdrawing acceptance removes both.
func TestGroupedSplitHoldsInternalRouteBack(t *testing.T) {
	ctx := context.Background()
	route := func(name, role string) *gatewayv1.HTTPRoute {
		rule := pathRule("/", prodRef("prod", nil))
		if role == tagRoleEdge {
			rule.Filters = []gatewayv1.HTTPRouteFilter{refStripFilter()}
		}
		return &gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace,
				Annotations: map[string]string{annotationTagRole: role}},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: testParentRefs(),
				Hostnames:       []gatewayv1.Hostname{statusHost},
				Rules:           []gatewayv1.HTTPRouteRule{rule},
			},
		}
	}
	edge, internal := route("group-edge", tagRoleEdge), route("group-internal", tagRoleInternal)
	exp := splitExperiment("experiment-dyn-group-gate", statusHost, 10)
	c := fake.NewClientBuilder().WithScheme(statusScheme(t)).
		WithObjects(edge, internal, gatewayFor(metav1.ConditionTrue), readyWorkload(exp)).
		WithStatusSubresource(edge, internal).Build()
	r := &ExperimentReconciler{Client: c, TrafficBackend: TrafficBackendGateway, GroupEdgeIsolation: true}
	exp.Spec.ExperimentGroup = new("checkout-v2")

	get := func(name string) *gatewayv1.HTTPRoute {
		t.Helper()
		rt := &gatewayv1.HTTPRoute{}
		if err := c.Get(ctx, client.ObjectKey{Name: name, Namespace: testNamespace}, rt); err != nil {
			t.Fatal(err)
		}
		return rt
	}
	setEdgeAccepted := func(status metav1.ConditionStatus) {
		t.Helper()
		rt := get(edge.Name)
		rt.Status.Parents = []gatewayv1.RouteParentStatus{{
			ParentRef:  rt.Spec.ParentRefs[0],
			Conditions: []metav1.Condition{{Type: string(gatewayv1.RouteConditionAccepted), Status: status}},
		}}
		if err := c.Status().Update(ctx, rt); err != nil {
			t.Fatal(err)
		}
	}
	reconcileSplit := func(wantReason string) {
		t.Helper()
		err := r.trafficRouter().ReconcileSplit(ctx, exp)
		if got := errorReason(err); got != wantReason {
			t.Fatalf("ReconcileSplit error = %v, want reason %q", err, wantReason)
		}
	}
	wantEdgeRefs := func(n int) {
		t.Helper()
		if got := len(get(edge.Name).Spec.Rules[0].BackendRefs); got != n {
			t.Fatalf("edge route has %d backend refs, want %d", got, n)
		}
	}

	reconcileSplit(reasonParentNotAccepted)
	wantEdgeRefs(1)
	if hasTagRules(get(internal.Name), exp) {
		t.Fatal("the internal route has tag rules before the edge is accepted")
	}

	setEdgeAccepted(metav1.ConditionTrue)
	reconcileSplit("")
	wantEdgeRefs(2)
	if !hasTagRules(get(internal.Name), exp) {
		t.Fatal("the internal route has no tag rules after the edge is accepted")
	}

	setEdgeAccepted(metav1.ConditionFalse)
	reconcileSplit(reasonParentNotAccepted)
	wantEdgeRefs(1)
	if hasTagRules(get(internal.Name), exp) {
		t.Fatal("the internal route kept its tag rules after the edge lost its parent")
	}
}
