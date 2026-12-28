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
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// newSharedRoute returns a fixture with exps on the gateway backend, all on the
// host of its route and with a ready pod.
func newSharedRoute(t *testing.T, objs []client.Object, exps ...*experimentalv1.Experiment) *sharedHost {
	t.Helper()
	for i, exp := range exps {
		exp.CreationTimestamp = metav1.NewTime(time.Now().Add(time.Duration(i-len(exps)) * time.Minute))
		objs = append(objs, readyWorkload(exp))
		if i > 0 {
			objs = append(objs, exp)
		}
	}
	return &sharedHost{newSafetyFixture(t, TrafficBackendGateway, exps[0], interceptor.Funcs{}, objs...)}
}

// TestSharedRouteLifecycle follows a route from one experiment to three and
// back, each reconciled on its own.
func TestSharedRouteLifecycle(t *testing.T) {
	h := newSharedRoute(t, nil, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10),
		splitExperiment(splitC, statusHost, 10))
	platform := storedRoute(t, h.c, statusRoute)
	wantWeights := func(when string, want ...int32) {
		t.Helper()
		if got := h.weights(); !slices.Equal(got, want) {
			t.Fatalf("%s: weights = %v, want %v", when, got, want)
		}
	}

	h.wantReason("alone", splitA, trafficReady)
	wantWeights("alone", 95, 5)
	h.wantReason("shared", splitB, trafficReady)
	wantWeights("shared", 85, 5, 10)
	h.wantReason("over the budget", splitC, reasonHostBudgetExceeded)
	wantWeights("over the budget", 85, 5, 10)

	// Further passes write nothing, whichever experiment they are for. A
	// write would start the next pass through the watch, without end.
	version := storedRoute(t, h.c, statusRoute).ResourceVersion
	for _, name := range []string{splitA, splitB, splitC, splitA} {
		h.try(name)
	}
	if got := storedRoute(t, h.c, statusRoute).ResourceVersion; got != version {
		t.Error("a pass without a change wrote the route")
	}

	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(8)) })
	h.wantReason("raised", splitA, trafficReady)
	wantWeights("raised", 82, 8, 10)

	// A stops. C's pass can come before A's own, and must not add to it.
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	h.wantReason("after A stopped", splitC, trafficReady)
	wantWeights("before A's own pass", 80, 10, 10)
	h.try(splitA)
	wantWeights("after A's own pass", 80, 10, 10)

	for _, name := range []string{splitB, splitC} {
		h.change(name, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
		h.try(name)
	}
	if got := storedRoute(t, h.c, statusRoute); !equality.Semantic.DeepEqual(got.Spec, platform.Spec) ||
		got.Annotations[annotationSplit] != "" {
		t.Errorf("the route is not restored: %+v", got)
	}
}

// TestSharedRouteDeletedExperiment checks that a deleted experiment leaves the
// route by its name alone, and the other keeps its share.
func TestSharedRouteDeletedExperiment(t *testing.T) {
	h := newSharedRoute(t, nil, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
	h.wantReason("alone", splitA, trafficReady)
	h.wantReason("shared", splitB, trafficReady)
	if reqs := h.r.experimentsForRoute(context.Background(), storedRoute(t, h.c, statusRoute)); len(reqs) != 2 {
		t.Errorf("the route maps to %v, want both experiments", reqs)
	}
	if err := h.c.Delete(context.Background(), h.stored()); err != nil {
		t.Fatal(err)
	}
	if err := h.pass(); err != nil {
		t.Fatal(err)
	}
	if got := h.weights(); !slices.Equal(got, []int32{90, 10}) {
		t.Errorf("weights = %v, want 90/10", got)
	}
}

// TestSharedRouteSurvivesEdits checks that the platform's changes to a shared
// route are kept when an experiment leaves it.
func TestSharedRouteSurvivesEdits(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10)
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{weightedRule("/a", 90, 10), weightedRule("/b", -1)}}}
	for _, exp := range []*experimentalv1.Experiment{b, a} {
		if err := applySplit(route, exp); err != nil {
			t.Fatal(err)
		}
	}
	route.Spec.Rules = slices.Insert(route.Spec.Rules, 0, weightedRule("/new", 7))
	stripSplit(route, a)
	// The new rule is split as well, as it is when one experiment is there.
	if got, want := weightsOf(route), [][]int32{{630, 70}, {8100, 900, 1000}, {90, 10}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("weights = %v, want %v", got, want)
	}

	// A route that can no longer take a split goes back to the platform's.
	route.Spec.Rules = append(route.Spec.Rules, weightedRule("/heavy", 20000))
	if err := applySplit(route, a); err == nil {
		t.Error("applySplit took weights over the limit")
	}
	stripSplit(route, a)
	if len(readSplitRecord(route).experiments()) != 0 || weightedBy(route, b) {
		t.Error("the route keeps a part of the splits")
	}
}

// TestSharedRouteTags checks a route that a grouped experiment and one without
// a group share: no request reaches the second with a tag that a client sent.
func TestSharedRouteTags(t *testing.T) {
	grouped, plain := groupedExperiment(splitA, statusHost), splitExperiment(splitB, statusHost, 10)
	match := &experimentalv1.TrafficMatch{Cookie: new("beta")}
	grouped.Spec.Match, plain.Spec.Match = match, match
	route := prodRoute("edge", statusHost, tagRoleEdge)
	platform := route.DeepCopy()
	for _, exp := range []*experimentalv1.Experiment{grouped, plain} {
		if err := applySplit(route, exp); err != nil {
			t.Fatal(err)
		}
	}

	if len(route.Spec.Rules) != 3 {
		t.Fatalf("the route has %d rules, want the platform's and one match rule each", len(route.Spec.Rules))
	}
	for _, rule := range route.Spec.Rules {
		for _, ref := range rule.BackendRefs {
			strips := stripsTag(rule) || slices.ContainsFunc(ref.Filters, isRefStripFilter)
			tags := slices.ContainsFunc(ref.Filters, func(f gatewayv1.HTTPRouteFilter) bool {
				return isHeaderModifier(f) && len(f.RequestHeaderModifier.Set) > 0
			})
			isGrouped := string(ref.Name) == serviceNameFor(grouped)
			if tags != isGrouped || strips == isGrouped {
				t.Errorf("ref %s: tags %v, strips %v; only the grouped one may keep a tag", ref.Name, tags, strips)
			}
		}
	}

	stripSplit(route, grouped)
	if !stripsTag(route.Spec.Rules[0]) || len(route.Spec.Rules) != 2 {
		t.Errorf("the strip is not back on the rule: %+v", route.Spec.Rules)
	}
	stripSplit(route, plain)
	if !equality.Semantic.DeepEqual(route, platform) {
		t.Errorf("the route is not restored: %+v", route)
	}
}

// TestSharedInternalRouteSettles checks that the tag rules of two experiments
// have one order, whichever was applied last, and copy only platform rules.
func TestSharedInternalRouteSettles(t *testing.T) {
	a, b := groupedExperiment(splitA, statusHost), groupedExperiment(splitB, statusHost)
	b.Spec.ExperimentGroup = new("other")
	route := prodRoute("internal", statusHost, tagRoleInternal)
	platform := route.DeepCopy()
	apply := func(exp *experimentalv1.Experiment) *gatewayv1.HTTPRoute {
		t.Helper()
		stripTagRules(route, exp)
		if err := applyTagRules(route, exp); err != nil {
			t.Fatal(err)
		}
		return route.DeepCopy()
	}
	apply(b)
	first := apply(a)
	if len(first.Spec.Rules) != 3 {
		t.Fatalf("the route has %d rules, want 3", len(first.Spec.Rules))
	}
	if second := apply(b); !equality.Semantic.DeepEqual(first, second) {
		t.Error("the rules move with each pass")
	}
	stripTagRules(route, a)
	stripTagRules(route, b)
	if !equality.Semantic.DeepEqual(route.Spec, platform.Spec) {
		t.Errorf("the route is not restored: %+v", route.Spec)
	}
}
