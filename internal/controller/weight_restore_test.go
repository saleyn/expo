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
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// weightedRule returns a rule for path with one production ref per weight; -1
// leaves the weight unset.
func weightedRule(path string, weights ...int32) gatewayv1.HTTPRouteRule {
	rule := gatewayv1.HTTPRouteRule{Matches: []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
		Type: new(gatewayv1.PathMatchPathPrefix), Value: new(path)}}}}
	for i, w := range weights {
		ref := gatewayv1.HTTPBackendRef{}
		ref.Name = gatewayv1.ObjectName("prod-" + string(rune('a'+i)))
		if w >= 0 {
			ref.Weight = new(w)
		}
		rule.BackendRefs = append(rule.BackendRefs, ref)
	}
	return rule
}

// weightsOf returns the weights of each rule, with -1 for an unset one.
func weightsOf(route *gatewayv1.HTTPRoute) [][]int32 {
	out := make([][]int32, 0, len(route.Spec.Rules))
	for _, rule := range route.Spec.Rules {
		ws := make([]int32, 0, len(rule.BackendRefs))
		for _, ref := range rule.BackendRefs {
			w := int32(-1)
			if ref.Weight != nil {
				w = *ref.Weight
			}
			ws = append(ws, w)
		}
		out = append(out, ws)
	}
	return out
}

func TestWeightsFollowTheirRule(t *testing.T) {
	insertFront := func(r *gatewayv1.HTTPRoute) {
		r.Spec.Rules = slices.Insert(r.Spec.Rules, 0, weightedRule("/new", 7))
	}
	editRecord := func(r *gatewayv1.HTTPRoute, edit func(*splitRecord)) {
		rec := readSplitRecord(r)
		edit(rec)
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		r.Annotations[annotationSplit] = string(data)
	}
	dropKeys := func(r *gatewayv1.HTTPRoute) { editRecord(r, func(rec *splitRecord) { rec.Keys = nil }) }
	rules := []gatewayv1.HTTPRouteRule{weightedRule("/a", 90, 10), weightedRule("/b", 50, 50), weightedRule("/c", -1)}

	for _, tc := range []struct {
		name    string
		percent int32
		rules   []gatewayv1.HTTPRouteRule
		edit    func(*gatewayv1.HTTPRoute)
		want    [][]int32
	}{
		{"unchanged", 10, rules, func(*gatewayv1.HTTPRoute) {}, [][]int32{{90, 10}, {50, 50}, {-1}}},
		{"rule inserted", 10, rules, insertFront, [][]int32{{7}, {90, 10}, {50, 50}, {-1}}},
		{"rule inserted at 100 percent", 100, rules, insertFront, [][]int32{{7}, {90, 10}, {50, 50}, {-1}}},
		{"rule inserted at 0 percent", 0, rules, insertFront, [][]int32{{7}, {90, 10}, {50, 50}, {-1}}},
		{"rules reordered", 25, rules, func(r *gatewayv1.HTTPRoute) { slices.Reverse(r.Spec.Rules) },
			[][]int32{{-1}, {50, 50}, {90, 10}}},
		{"rule removed", 10, rules, func(r *gatewayv1.HTTPRoute) { r.Spec.Rules = r.Spec.Rules[1:] },
			[][]int32{{50, 50}, {-1}}},
		{"matches edited and rule inserted", 10, rules, func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules[0].Matches[0].Path.Value = new("/a2")
			insertFront(r)
		}, [][]int32{{7}, {90, 10}, {50, 50}, {-1}}},
		{"two rules with the same matches", 10,
			[]gatewayv1.HTTPRouteRule{weightedRule("/a", 90, 10), weightedRule("/a", 30, 70)}, insertFront,
			[][]int32{{7}, {90, 10}, {30, 70}}},
		{"one of two rules with the same matches removed", 10,
			[]gatewayv1.HTTPRouteRule{weightedRule("/a", 90, 10), weightedRule("/a", 30, 70)},
			func(r *gatewayv1.HTTPRoute) { r.Spec.Rules = r.Spec.Rules[1:] }, [][]int32{{30, 70}}},
		{"known rule with weights edited by hand", 10, rules, func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules[0].BackendRefs[0].Weight = new(int32(3))
			insertFront(r)
		}, [][]int32{{7}, {90, 10}, {50, 50}, {-1}}},
		{"record of an earlier release", 10, rules, dropKeys, [][]int32{{90, 10}, {50, 50}, {-1}}},
		{"record of an earlier release and rule inserted", 10, rules, func(r *gatewayv1.HTTPRoute) {
			dropKeys(r)
			insertFront(r)
		}, [][]int32{{7}, {90, 10}, {50, 50}, {1}}},
		{"weights edited by hand", 10, rules, func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules[0].BackendRefs[0].Weight = new(int32(3))
			dropKeys(r)
		}, [][]int32{{90, 10}, {50, 50}, {-1}}},
		{"record lost", 10, rules[:1], func(r *gatewayv1.HTTPRoute) { r.Annotations = nil }, [][]int32{{8100, 900}}},
		{"rule rewritten by another writer", 10, rules[:1], func(r *gatewayv1.HTTPRoute) {
			rule := &r.Spec.Rules[0]
			rule.Matches[0].Path.Value = new("/z")
			rule.BackendRefs = rule.BackendRefs[1:]
			rule.BackendRefs[0].Weight = new(int32(5))
		}, [][]int32{{5}}},
		{"nothing tells the weights", 100, rules[:1], func(r *gatewayv1.HTTPRoute) {
			dropKeys(r)
			editRecord(r, func(rec *splitRecord) { rec.Weights = nil })
		}, [][]int32{{-1, -1}}},
		{"experiment is the only backend left", 10, rules[:1], func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules[0].BackendRefs = r.Spec.Rules[0].BackendRefs[2:]
		}, [][]int32{nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-restore", statusHost, tc.percent)
			route := (&gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: exp.Namespace},
				Spec: gatewayv1.HTTPRouteSpec{Rules: tc.rules}}).DeepCopy()
			if err := applySplit(route, exp); err != nil {
				t.Fatal(err)
			}
			tc.edit(route)
			stripSplit(route, exp)
			if got := weightsOf(route); !slices.EqualFunc(got, tc.want, slices.Equal) {
				t.Errorf("weights = %v, want %v", got, tc.want)
			}
			if weightedBy(route, exp) {
				t.Error("the route still carries the experiment")
			}
		})
	}
}

func TestUnscaledWeightsNeedTheFormOfASplit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		weights []int32
		share   int32
	}{
		{"all zero", []int32{0, 0}, 0},
		{"sum is no multiple of 100", []int32{90, 5}, 10},
		{"share does not divide", []int32{250, 25}, 25},
		{"experiment has everything", []int32{0, 0}, 1000},
		{"weights do not divide", []int32{85, 5}, 10},
	} {
		if got := unscaledWeights(weightedRule("/", tc.weights...).BackendRefs, tc.share); got != nil {
			t.Errorf("%s: unscaledWeights = %v, want nil", tc.name, got)
		}
	}
}

// TestSplitRecordStaysReadable checks that the record keeps the fields that an
// earlier release reads, for a rollback while an experiment runs.
func TestSplitRecordStaysReadable(t *testing.T) {
	exp := splitExperiment("experiment-dyn-record", statusHost, 10)
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{weightedRule("/", 3)}}}
	if err := applySplit(route, exp); err != nil {
		t.Fatal(err)
	}
	var old struct {
		Experiment string     `json:"experiment"`
		Weights    [][]*int32 `json:"weights"`
	}
	if err := json.Unmarshal([]byte(route.Annotations[annotationSplit]), &old); err != nil {
		t.Fatal(err)
	}
	if old.Experiment != exp.Name || len(old.Weights) != 1 || *old.Weights[0][0] != 3 {
		t.Errorf("record = %+v", old)
	}
}

// TestConfigErrorTakesTheSplitOffTheRoute checks that an experiment which turns
// Failed over the routes in its namespace leaves no weights behind, retries the
// cleanup when it fails, and claims no traffic only once it is done.
func TestConfigErrorTakesTheSplitOffTheRoute(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(context.Context, client.Client, *gatewayv1.HTTPRoute) error
	}{
		{"route loses the host", reasonNoMatchingRoute,
			func(ctx context.Context, c client.Client, route *gatewayv1.HTTPRoute) error {
				route.Spec.Hostnames = []gatewayv1.Hostname{"renamed.example.com"}
				return c.Update(ctx, route)
			}},
		{"second route lists the host", reasonTrafficConfigError,
			func(ctx context.Context, c client.Client, _ *gatewayv1.HTTPRoute) error {
				return c.Create(ctx, prodRoute("second", statusHost, ""))
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-lost", statusHost, 10)
			fail := false
			f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*gatewayv1.HTTPRoute); ok && fail {
						return errAPI
					}
					return c.Update(ctx, obj, opts...)
				},
			}, readyWorkload(exp))
			if err := f.pass(); err != nil {
				t.Fatal(err)
			}
			route := storedRoute(t, f.c, statusRoute)
			if !weightedBy(route, exp) {
				t.Fatal("the route is not weighted")
			}
			if err := tc.change(context.Background(), f.c, route); err != nil {
				t.Fatal(err)
			}
			fail = true
			if err := f.pass(); !errors.Is(err, errAPI) {
				t.Errorf("pass = %v, want the failed update", err)
			}
			if got := f.stored(); got.Status.TrafficServing != servingTenPercent {
				t.Errorf("serving %s while the weights are still there", got.Status.TrafficServing)
			}
			fail = false
			_ = f.pass()
			got := f.stored()
			if got.Status.Phase != experimentalv1.PhaseFailed || trafficCondition(got).Reason != tc.reason ||
				got.Status.TrafficServing != "0%" {
				t.Errorf("phase %s, reason %s, serving %s",
					got.Status.Phase, trafficCondition(got).Reason, got.Status.TrafficServing)
			}
			if weightedBy(storedRoute(t, f.c, statusRoute), exp) {
				t.Error("the route still sends requests to the experiment")
			}
		})
	}
}

// TestRetriesStayFrequent checks the longest delay after which a failing or
// waiting experiment is looked at again, and so how late its TTL can end.
func TestRetriesStayFrequent(t *testing.T) {
	limiter := newRetryLimiter()
	req := reconcile.Request{}
	first, last := limiter.When(req), time.Duration(0)
	for range 50 {
		last = limiter.When(req)
	}
	if first > time.Second || last != maxRetryDelay {
		t.Errorf("retry delays go from %v to %v, want up to %v", first, last, maxRetryDelay)
	}
}
