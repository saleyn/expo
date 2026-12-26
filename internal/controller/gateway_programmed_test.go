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
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// gatewayFor returns the parent Gateway of the fixture's route, with the
// Programmed condition and listener statuses given.
func gatewayFor(programmed metav1.ConditionStatus, listeners ...gatewayv1.ListenerStatus) *gatewayv1.Gateway {
	return &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Name: testGateway, Namespace: testNamespace},
		Status: gatewayv1.GatewayStatus{
			Conditions: []metav1.Condition{{
				Type:   string(gatewayv1.GatewayConditionProgrammed),
				Status: programmed,
			}},
			Listeners: listeners,
		},
	}
}

// listenerFor returns a listener status with its Programmed condition.
func listenerFor(name string, programmed metav1.ConditionStatus) gatewayv1.ListenerStatus {
	return gatewayv1.ListenerStatus{
		Name: gatewayv1.SectionName(name),
		Conditions: []metav1.Condition{{
			Type:   string(gatewayv1.ListenerConditionProgrammed),
			Status: programmed,
		}},
	}
}

// setGateway creates the Gateway, or replaces its status when it exists.
func (f *transitionFixture) setGateway(gw *gatewayv1.Gateway) {
	f.t.Helper()
	ctx := context.Background()
	stored := &gatewayv1.Gateway{}
	if err := f.c.Get(ctx, client.ObjectKeyFromObject(gw), stored); err != nil {
		if err := f.c.Create(ctx, gw); err != nil {
			f.t.Fatal(err)
		}
		return
	}
	stored.Status = gw.Status
	if err := f.c.Update(ctx, stored); err != nil {
		f.t.Fatal(err)
	}
}

// TestParentProgrammedGatesTheSplit checks that an accepted route carries the
// weights only while its parent Gateway is Programmed, and that the weights are
// removed again when the Gateway stops being Programmed.
func TestParentProgrammedGatesTheSplit(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	f.setGateway(gatewayFor(metav1.ConditionFalse))
	f.accept(metav1.ConditionTrue)

	_, exp := f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})
	if exp.Status.Phase != experimentalv1.PhasePending {
		t.Fatalf("phase = %q while the parent is not Programmed, want %q",
			exp.Status.Phase, experimentalv1.PhasePending)
	}

	f.setGateway(gatewayFor(metav1.ConditionTrue))
	_, exp = f.reconcile("")
	f.wantWeights([]int32{90, 10})
	if exp.Status.Phase != experimentalv1.PhaseRunning {
		t.Fatalf("phase = %q once the parent is Programmed, want %q",
			exp.Status.Phase, experimentalv1.PhaseRunning)
	}

	f.setGateway(gatewayFor(metav1.ConditionFalse))
	_, exp = f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})
	if readSplitRecord(f.storedRoute()) != nil {
		t.Fatal("the split record stayed on a route whose parent is not Programmed")
	}
	if exp.Status.Phase != experimentalv1.PhasePending {
		t.Fatalf("phase = %q after the parent stopped being Programmed, want %q",
			exp.Status.Phase, experimentalv1.PhasePending)
	}
}

// TestParentProgrammedChecksTheNamedListener checks that a parentRef with a
// sectionName is held to that listener's Programmed status, not the Gateway's.
func TestParentProgrammedChecksTheNamedListener(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	rt := f.storedRoute()
	rt.Spec.ParentRefs[0].SectionName = new(gatewayv1.SectionName("web"))
	if err := f.c.Update(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	f.accept(metav1.ConditionTrue)

	f.setGateway(gatewayFor(metav1.ConditionTrue, listenerFor("web", metav1.ConditionFalse)))
	f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})

	f.setGateway(gatewayFor(metav1.ConditionFalse, listenerFor("web", metav1.ConditionTrue)))
	f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})

	f.setGateway(gatewayFor(metav1.ConditionTrue, listenerFor("web", metav1.ConditionTrue)))
	f.reconcile("")
	f.wantWeights([]int32{90, 10})

	// A listener that the Gateway status does not list is not Programmed.
	f.setGateway(gatewayFor(metav1.ConditionTrue, listenerFor("other", metav1.ConditionTrue)))
	f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})
}

// programmedGatewayIn returns the test Gateway, Programmed, in namespace.
func programmedGatewayIn(namespace string) *gatewayv1.Gateway {
	gw := gatewayFor(metav1.ConditionTrue)
	gw.Namespace = namespace
	return gw
}

// ensureProgrammedGateway creates the test Gateway in the envtest API server,
// or replaces its status, so that routes it accepts are Programmed for it.
func ensureProgrammedGateway(ctx context.Context, c client.Client) error {
	gw := &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Name: testGateway, Namespace: testNamespace},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "test-class",
			Listeners: []gatewayv1.Listener{{
				Name: "http", Port: 80, Protocol: gatewayv1.HTTPProtocolType,
			}},
		},
	}
	status := gatewayv1.GatewayStatus{Conditions: []metav1.Condition{{
		Type:               string(gatewayv1.GatewayConditionProgrammed),
		Status:             metav1.ConditionTrue,
		Reason:             string(gatewayv1.GatewayReasonProgrammed),
		Message:            "Programmed by the test",
		LastTransitionTime: metav1.Now(),
	}}}
	stored := &gatewayv1.Gateway{}
	err := c.Get(ctx, client.ObjectKeyFromObject(gw), stored)
	switch {
	case apierrors.IsNotFound(err):
		if err := c.Create(ctx, gw); err != nil {
			return err
		}
		stored = gw
	case err != nil:
		return err
	}
	stored.Status = status
	return c.Status().Update(ctx, stored)
}

// TestMissingParentGatewayBlocks checks that a route accepted by a parent
// Gateway object that does not exist is not Programmed, so no weights are
// written and the experiment waits.
func TestMissingParentGatewayBlocks(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	if err := f.c.Delete(context.Background(), gatewayFor(metav1.ConditionTrue)); err != nil {
		t.Fatal(err)
	}
	f.accept(metav1.ConditionTrue)
	_, exp := f.reconcile(reasonParentNotProgrammed)
	f.wantWeights([]int32{1})
	if exp.Status.Phase != experimentalv1.PhasePending {
		t.Fatalf("phase = %q for a missing parent Gateway, want %q",
			exp.Status.Phase, experimentalv1.PhasePending)
	}
}

// TestExperimentsForGatewayFollowsRouteParents checks that a Gateway change
// reconciles the experiments of the routes that name it, and no others.
func TestExperimentsForGatewayFollowsRouteParents(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	ctx := context.Background()

	requests := f.r.experimentsForGateway(ctx, gatewayFor(metav1.ConditionTrue))
	if len(requests) != 1 || requests[0].Name != f.key.Name {
		t.Fatalf("requests for the parent Gateway = %v, want one for %s", requests, f.key.Name)
	}

	other := &gatewayv1.Gateway{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: testNamespace}}
	if got := f.r.experimentsForGateway(ctx, other); len(got) != 0 {
		t.Fatalf("requests for an unrelated Gateway = %v, want none", got)
	}
}
