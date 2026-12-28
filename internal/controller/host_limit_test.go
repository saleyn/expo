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
	"strings"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestOperatorRaisesHostBudget checks on both backends that an experiment may
// exceed the default budget only while the production object of its host allows
// it, and that the experiment itself cannot.
func TestOperatorRaisesHostBudget(t *testing.T) {
	for _, backend := range []string{TrafficBackendNginx, TrafficBackendGateway} {
		t.Run(backend, func(t *testing.T) {
			exp := splitExperiment(splitA, statusHost, 50)
			exp.Annotations = map[string]string{annotationMaxTraffic: "100"}
			h := newSharedHost(t, exp, splitExperiment(splitB, statusHost, 10))
			h.r.TrafficBackend = backend
			allow := func(value string) {
				t.Helper()
				var prod client.Object = storedRoute(t, h.c, statusRoute)
				if backend == TrafficBackendNginx {
					name := productionIngressFor(testNamespace, statusHost, "/").Name
					prod = &networkingv1.Ingress{}
					if err := h.c.Get(context.Background(), client.ObjectKey{Name: name, Namespace: testNamespace}, prod); err != nil {
						t.Fatal(err)
					}
				}
				annotations := prod.GetAnnotations()
				if annotations == nil {
					annotations = map[string]string{}
				}
				annotations[annotationMaxTraffic] = value
				prod.SetAnnotations(annotations)
				if err := h.c.Update(context.Background(), prod); err != nil {
					t.Fatal(err)
				}
			}

			h.wantReason("by default", splitA, reasonHostBudgetExceeded)
			res, err := h.r.Reconcile(context.Background(), ctrl.Request{
				NamespacedName: client.ObjectKey{Name: splitA, Namespace: testNamespace}})
			if err != nil || (backend == TrafficBackendNginx && res.RequeueAfter != ingressRecheckInterval) {
				t.Errorf("pass = %v, %v; want another look at the Ingress soon", res, err)
			}

			allow("50%")
			got := h.wantReason("with an invalid value", splitA, reasonHostBudgetExceeded)
			if !strings.Contains(got.Status.Message, `"50%"`) {
				t.Errorf("message %q does not name the invalid value", got.Status.Message)
			}

			allow("50")
			if got := h.wantReason("allowed", splitA, trafficReady); got.Status.TrafficServing != "50%" {
				t.Errorf("trafficServing = %q, want 50%%", got.Status.TrafficServing)
			}
			h.wantReason("over the raised budget", splitB, reasonHostBudgetExceeded)

			allow("40")
			got = h.wantReason("lowered", splitA, reasonHostBudgetExceeded)
			if got.Status.TrafficServing != servingNothing {
				t.Errorf("trafficServing = %q after the budget was lowered, want 0%%", got.Status.TrafficServing)
			}
		})
	}
}

// budgetIngresses returns one Ingress per value, annotated with it as the budget.
// An empty value leaves the annotation out.
func budgetIngresses(values ...string) []client.Object {
	out := make([]client.Object, 0, len(values))
	for _, v := range values {
		ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "budget-ingress"}}
		if v != "" {
			ing.Annotations = map[string]string{annotationMaxTraffic: v}
		}
		out = append(out, ing)
	}
	return out
}

func TestLimitOf(t *testing.T) {
	objs := budgetIngresses
	for name, tc := range map[string]struct {
		objs    []client.Object
		want    int32
		invalid bool
	}{
		"no object":              {nil, 20, false},
		"no annotation":          {objs(""), 20, false},
		"raised":                 {objs("100"), 100, false},
		"lowered":                {objs("5"), 5, false},
		"nothing allowed":        {objs("0"), 0, false},
		"one of two annotated":   {objs("", "60"), 60, false},
		"the lowest of two":      {objs("60", "40"), 40, false},
		"over 100":               {objs("101"), 20, true},
		"negative":               {objs("-1"), 20, true},
		"invalid next to higher": {objs("60", "all"), 20, true},
	} {
		if got := limitOf(tc.objs, DefaultHostTrafficPercent); got.percent != tc.want || (got.invalid != "") != tc.invalid {
			t.Errorf("%s: limitOf = %+v, want %d, invalid %t", name, got, tc.want, tc.invalid)
		}
	}
}

// TestClusterSetsHostBudget checks the default budget that the manager is set
// to: it can be from 0 to 50, and an operator can still allow one application
// more.
func TestClusterSetsHostBudget(t *testing.T) {
	for _, tc := range []struct {
		set  *int32
		want int32
	}{{nil, 20}, {new(int32(5)), 5}, {new(int32(0)), 0}, {new(int32(50)), 50}, {new(int32(60)), 50}} {
		r := &ExperimentReconciler{HostTrafficPercent: tc.set}
		if got := limitOf(nil, r.defaultHostTraffic()).percent; got != tc.want {
			t.Errorf("without an annotation: %d, want %d", got, tc.want)
		}
		if got := limitOf(budgetIngresses("x"), r.defaultHostTraffic()).percent; got != tc.want {
			t.Errorf("with an invalid annotation: %d, want %d", got, tc.want)
		}
		if got := limitOf(budgetIngresses("70"), r.defaultHostTraffic()).percent; got != 70 {
			t.Errorf("with an annotation: %d, want 70", got)
		}
	}

	for _, backend := range []string{TrafficBackendNginx, TrafficBackendGateway} {
		h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 1))
		h.r.TrafficBackend, h.r.HostTrafficPercent = backend, new(int32(5))
		h.wantReason(backend+" within the lower default", splitA, trafficReady)
		got := h.wantReason(backend+" over the lower default", splitB, reasonHostBudgetExceeded)
		if !strings.Contains(got.Status.Message, "5% of its 5% traffic budget") {
			t.Errorf("%s: message %q does not give the budget in effect", backend, got.Status.Message)
		}
	}
}

// TestRaisedBudgetIsShared checks that experiments on a shared host may use a
// raised budget together.
func TestRaisedBudgetIsShared(t *testing.T) {
	exps := []*experimentalv1.Experiment{splitExperiment(splitA, statusHost, 30), splitExperiment(splitB, statusHost, 20)}
	h := newSharedHost(t, exps...)
	prod := &networkingv1.Ingress{}
	key := client.ObjectKeyFromObject(productionIngressFor(testNamespace, statusHost, "/"))
	if err := h.c.Get(context.Background(), key, prod); err != nil {
		t.Fatal(err)
	}
	prod.Annotations = map[string]string{annotationMaxTraffic: "50"}
	if err := h.c.Update(context.Background(), prod); err != nil {
		t.Fatal(err)
	}
	h.share(splitA, splitB)
	ing := h.wantCanary("shared", splitterNameFor(statusHost), "50")
	if _, ok := ing.Annotations[annotationMaxTraffic]; ok {
		t.Error("the canary copies the budget annotation")
	}
}
