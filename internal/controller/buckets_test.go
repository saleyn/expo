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
	"fmt"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/equality"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// stickyExperiment returns a split experiment that divides the host by user.
func stickyExperiment(name string, percent int32) *experimentalv1.Experiment {
	exp := splitExperiment(name, statusHost, percent)
	exp.Spec.SplitBy = experimentalv1.SplitByUser
	return exp
}

func TestPickBuckets(t *testing.T) {
	first := firstBucket(splitA)
	at := func(offsets ...int32) []int32 {
		buckets := make([]int32, len(offsets))
		for i, o := range offsets {
			buckets[i] = (first + o) % bucketCount
		}
		return buckets
	}
	all := make([]int32, bucketCount)
	for i := range all {
		all[i] = int32(i)
	}
	for _, tc := range []struct {
		name                    string
		want                    int32
		owned, routed, reserved []int32
		picked                  []int32
	}{
		{name: "new", want: 3, picked: at(0, 1, 2)},
		{name: "skips the buckets of others", want: 3, routed: at(1), reserved: at(2), picked: at(0, 3, 4)},
		{name: "rises", want: 4, owned: at(7, 0), picked: at(7, 0, 1, 2)},
		{name: "falls", want: 1, owned: at(7, 0, 1), picked: at(7)},
		{name: "keeps an own bucket that another only reserves", want: 2, owned: at(5, 6), reserved: at(5), picked: at(5, 6)},
		{name: "gives up a bucket that another has on the route", want: 2, owned: at(5, 6), routed: at(5), picked: at(6, 0)},
		{name: "ignores values that are no bucket", want: 1, owned: []int32{-1, 100}, picked: at(0)},
		{name: "too few are free", want: 5, routed: all[:97], picked: nil},
		{name: "none", want: 0, owned: at(1), picked: nil},
	} {
		got := pickBuckets(splitA, tc.want, tc.owned, tc.routed, tc.reserved)
		if tc.name == "too few are free" {
			if len(got) != 3 {
				t.Errorf("%s: got %v, want the 3 free ones", tc.name, got)
			}
			continue
		}
		if !slices.Equal(got, tc.picked) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.picked)
		}
	}
	if got := pickBuckets(splitA, bucketCount, nil, nil, nil); len(got) != bucketCount {
		t.Errorf("all: got %d buckets", len(got))
	}
	// Names that follow each other must not start at one place.
	starts := map[int32]bool{}
	for i := range 20 {
		starts[firstBucket(fmt.Sprintf("experiment-dyn-checkout-v%d", i))] = true
	}
	if len(starts) < 10 {
		t.Errorf("20 names start at only %d buckets", len(starts))
	}
}

// bucketsServed returns, for each service, the buckets that reach it on path.
func bucketsServed(route *gatewayv1.HTTPRoute, path string) map[string][]int32 {
	served := map[string][]int32{}
	for b := range int32(bucketCount) {
		by := servedBy(pickRule(route, path, map[string]string{bucketHeader: fmt.Sprintf("%02d", b)}))
		served[by] = append(served[by], b)
	}
	return served
}

func TestStickySplitRoute(t *testing.T) {
	first, second := stickyExperiment(selectFirst, 10), stickyExperiment(selectSecond, 3)
	first.Status.Buckets = []int32{37, 5, 6, 7, 8, 9, 10, 11, 12, 13}
	second.Status.Buckets = []int32{99, 0, 1}
	second.Spec.SelectByHeader = true
	third := splitExperiment("experiment-dyn-third", statusHost, 0)
	third.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new("beta")}
	route := routeOf(pathRule("/", prodRef(prodWeb, nil)), pathRule("/api", prodRef("api", new(int32(3))), prodRef("api2", nil)))
	route.Annotations = map[string]string{annotationEdgeBuckets: labelValueTrue}
	platform := route.DeepCopy()
	mustApply(t, route, first, second)

	if !equality.Semantic.DeepEqual(route.Spec.Rules[:2], platform.Spec.Rules) {
		t.Errorf("the production rules changed: %+v", route.Spec.Rules[:2])
	}
	mustApply(t, route, third)
	firstSvc, secondSvc := selectFirst+"-svc", selectSecond+"-svc"
	for path, production := range map[string]string{"/": prodWeb, "/api/x": "api+api2"} {
		served := bucketsServed(route, path)
		slices.Sort(first.Status.Buckets)
		if !slices.Equal(served[firstSvc], first.Status.Buckets) || !slices.Equal(served[secondSvc], []int32{0, 1, 99}) ||
			len(served[production]) != 87 {
			t.Errorf("%s: buckets are served by %v", path, served)
		}
	}
	for _, tc := range []struct{ name, bucket, choose, cookie, want string }{
		{name: "no bucket", want: prodWeb},
		{name: "invalid bucket", bucket: "abc", want: prodWeb},
		{name: "longer than a bucket", bucket: "370", want: prodWeb},
		{name: "name before bucket", bucket: "37", choose: shortSecond, want: secondSvc},
		{name: "production before bucket", bucket: "37", choose: experimentalv1.SelectProduction, want: prodWeb},
		{name: "unknown name", bucket: "37", choose: "typo", want: firstSvc},
		{name: "match before bucket", bucket: "37", cookie: "beta=always", want: "experiment-dyn-third-svc"},
	} {
		headers := map[string]string{}
		for name, value := range map[string]string{bucketHeader: tc.bucket, selectHeader: tc.choose, "cookie": tc.cookie} {
			if value != "" {
				headers[name] = value
			}
		}
		if got := servedBy(pickRule(route, "/", headers)); got != tc.want {
			t.Errorf("%s: served by %s, want %s", tc.name, got, tc.want)
		}
	}

	// Without the annotation, the splits by user are not applied again. With it,
	// each leaves on its own, and the last one restores the route.
	declared := route.DeepCopy()
	delete(route.Annotations, annotationEdgeBuckets)
	stripSplit(route, third)
	if got := bucketsServed(route, "/"); len(got[prodWeb]) != bucketCount {
		t.Errorf("without the annotation the buckets are served by %v", got)
	}
	stripSplit(declared, first)
	if got := bucketsServed(declared, "/"); len(got[secondSvc]) != 3 || len(got[prodWeb]) != 97 {
		t.Errorf("after one left, the buckets are served by %v", got)
	}
	stripSplit(declared, third)
	stripSplit(declared, second)
	if !equality.Semantic.DeepEqual(declared, platform) {
		t.Errorf("the route is not restored: %+v", declared.Spec.Rules)
	}
}

// TestStickyGroup checks that a grouped experiment that is split by user sets the
// tag on its own rule, while the production rule keeps its strip.
func TestStickyGroup(t *testing.T) {
	rule := pathRule("/", prodRef(prodWeb, nil))
	rule.Filters = []gatewayv1.HTTPRouteFilter{refStripFilter()}
	exp := stickyExperiment(selectFirst, 1)
	exp.Spec.ExperimentGroup = new("checkout")
	exp.Status.Buckets = []int32{37}
	route := routeOf(rule)
	platform := route.DeepCopy()
	mustApply(t, route, exp)
	if !equality.Semantic.DeepEqual(route.Spec.Rules[0], platform.Spec.Rules[0]) {
		t.Errorf("the production rule changed: %+v", route.Spec.Rules[0])
	}
	picked := pickRule(route, "/", map[string]string{bucketHeader: "37"})
	if servedBy(picked) != selectFirst+"-svc" || stripsTag(*picked) ||
		!slices.ContainsFunc(picked.BackendRefs[0].Filters, isHeaderModifier) {
		t.Errorf("the bucket rule does not set the tag: %+v", picked)
	}
	stripSplit(route, exp)
	if !equality.Semantic.DeepEqual(route.Spec, platform.Spec) {
		t.Errorf("the route is not restored: %+v", route.Spec.Rules)
	}
}

// TestStickyFiveRulesThreeExperiments is the size that the documentation gives.
func TestStickyFiveRulesThreeExperiments(t *testing.T) {
	rules := make([]gatewayv1.HTTPRouteRule, 0, 5)
	for i := range 5 {
		rules = append(rules, pathRule(fmt.Sprintf("/p%d", i), prodRef(fmt.Sprintf("svc%d", i), nil)))
	}
	route := routeOf(rules...)
	route.Annotations = map[string]string{annotationEdgeBuckets: labelValueTrue}
	for i := range int32(3) {
		exp := stickyExperiment(fmt.Sprintf("experiment-dyn-e%d", i), 1)
		exp.Spec.SelectByHeader = true
		exp.Status.Buckets = []int32{i}
		mustApply(t, route, exp)
	}
	if got := len(route.Spec.Rules); got != maxRouteRules {
		t.Errorf("the route has %d rules, want %d", got, maxRouteRules)
	}
}

// newStickyRoute returns a fixture whose route declares that the edge sets
// buckets.
func newStickyRoute(t *testing.T, exps ...*experimentalv1.Experiment) *sharedHost {
	t.Helper()
	h := newSharedRoute(t, nil, exps...)
	h.annotate(labelValueTrue)
	return h
}

func (h *sharedHost) annotate(value string) {
	h.t.Helper()
	route := storedRoute(h.t, h.c, statusRoute)
	if route.Annotations == nil {
		route.Annotations = map[string]string{}
	}
	route.Annotations[annotationEdgeBuckets] = value
	if err := h.c.Update(context.Background(), route); err != nil {
		h.t.Fatal(err)
	}
}

// wantBuckets checks that exactly buckets reach the named experiment.
func (h *sharedHost) wantBuckets(when, name string, buckets []int32) {
	h.t.Helper()
	got := bucketsServed(storedRoute(h.t, h.c, statusRoute), "/")[name+"-svc"]
	want := slices.Sorted(slices.Values(buckets))
	if !slices.Equal(got, want) {
		h.t.Errorf("%s: %s serves buckets %v, want %v", when, name, got, want)
	}
}

// TestStickyLifecycle follows two sticky experiments through full passes: the
// percentage rises and falls, pods stop being ready, and one leaves.
func TestStickyLifecycle(t *testing.T) {
	h := newStickyRoute(t, stickyExperiment(splitA, 5), stickyExperiment(splitB, 10))
	five := h.wantReason("start", splitA, trafficReady).Status.Buckets
	if len(five) != 5 || five[0] != firstBucket(splitA) {
		t.Fatalf("buckets = %v, want 5 from %d", five, firstBucket(splitA))
	}
	h.wantBuckets("start", splitA, five)
	ofB := h.wantReason("joined", splitB, trafficReady).Status.Buckets
	h.wantBuckets("joined", splitB, ofB)
	if slices.ContainsFunc(ofB, func(b int32) bool { return slices.Contains(five, b) }) {
		t.Errorf("both own a bucket: %v and %v", five, ofB)
	}

	percent := func(p int32) func(*experimentalv1.Experiment) {
		return func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(p) }
	}
	h.change(splitA, percent(10))
	ten := h.wantReason("raised", splitA, trafficReady).Status.Buckets
	if len(ten) != 10 || !slices.Equal(ten[:5], five) {
		t.Errorf("raised: buckets = %v, want 10 that start with %v", ten, five)
	}
	h.wantBuckets("raised", splitA, ten)
	h.wantBuckets("raised", splitB, ofB)
	h.change(splitA, percent(5))
	if got := h.wantReason("lowered", splitA, trafficReady).Status.Buckets; !slices.Equal(got, five) {
		t.Errorf("lowered: buckets = %v, want %v", got, five)
	}

	version := storedRoute(t, h.c, statusRoute).ResourceVersion
	h.try(splitB)
	h.try(splitA)
	if storedRoute(t, h.c, statusRoute).ResourceVersion != version {
		t.Error("a pass without a change wrote the route")
	}

	// A's pods stop being ready. Its users get production, and B, which now takes
	// more, must leave A's buckets alone.
	h.setReady(0)
	h.wantReason("unready", splitA, reasonWorkloadNotReady)
	h.wantBuckets("unready", splitA, nil)
	h.change(splitB, percent(15))
	ofB = h.wantReason("raised next to a waiting one", splitB, trafficReady).Status.Buckets
	h.setReady(1)
	if got := h.wantReason("ready again", splitA, trafficReady).Status.Buckets; !slices.Equal(got, five) {
		t.Errorf("ready again: buckets = %v, want %v", got, five)
	}
	h.wantBuckets("ready again", splitA, five)
	h.wantBuckets("ready again", splitB, ofB)

	// A status write that was lost: the route's record says what users get.
	exp := h.stored()
	exp.Status.Buckets = nil
	if err := h.c.Status().Update(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	if got := h.wantReason("lost status", splitA, trafficReady).Status.Buckets; !slices.Equal(got, five) {
		t.Errorf("lost status: buckets = %v, want %v", got, five)
	}

	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	if got := h.try(splitA).Status.Buckets; len(got) != 0 {
		t.Errorf("disabled: still owns %v", got)
	}
	h.wantBuckets("A left", splitA, nil)
	h.wantBuckets("A left", splitB, ofB)
}

// TestStickyChangesSplitBy moves a running experiment to a split by request and
// back.
func TestStickyChangesSplitBy(t *testing.T) {
	h := newStickyRoute(t, stickyExperiment(splitA, 10))
	h.wantReason("sticky", splitA, trafficReady)
	if got := h.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("sticky: weights = %v, want production alone", got)
	}
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.SplitBy = experimentalv1.SplitByRequest })
	if got := h.wantReason("by request", splitA, trafficReady).Status.Buckets; got != nil {
		t.Errorf("by request: still owns %v", got)
	}
	h.wantBuckets("by request", splitA, nil)
	if got := h.weights(); !slices.Equal(got, []int32{90, 10}) {
		t.Errorf("by request: weights = %v", got)
	}
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.SplitBy = experimentalv1.SplitByUser })
	h.wantBuckets("sticky again", splitA, h.wantReason("sticky again", splitA, trafficReady).Status.Buckets)
	if got := h.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("sticky again: weights = %v", got)
	}
}

// TestSplitByConflict checks that the experiment that is routed keeps the host,
// also when the other one's spec changes before its own pass.
func TestSplitByConflict(t *testing.T) {
	h := newStickyRoute(t, stickyExperiment(splitA, 5), stickyExperiment(splitB, 5))
	h.wantReason("start", splitA, trafficReady)
	h.wantReason("start", splitB, trafficReady)
	h.change(splitB, func(e *experimentalv1.Experiment) { e.Spec.SplitBy = experimentalv1.SplitByRequest })
	h.wantReason("before B's own pass", splitA, trafficReady)
	refused := h.wantReason("B by request", splitB, reasonSplitByConflict)
	if msg := trafficCondition(refused).Message; !strings.Contains(msg, splitA) {
		t.Errorf("the message does not name %s: %s", splitA, msg)
	}
	h.wantReason("after B was refused", splitA, trafficReady)
	h.wantBuckets("after B was refused", splitB, nil)

	h.change(splitB, func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(0)) })
	h.wantReason("without a percentage", splitB, trafficReady)
}

// TestStickyWithoutFreeBuckets checks the message when waiting experiments hold
// the buckets that the traffic budget would allow.
func TestStickyWithoutFreeBuckets(t *testing.T) {
	waiting := stickyExperiment(splitB, 5)
	for b := range int32(96) {
		waiting.Status.Buckets = append(waiting.Status.Buckets, b)
	}
	setCondition(&waiting.Status, experimentalv1.ConditionTrafficRouted, "False", reasonWorkloadNotReady, "")
	h := newStickyRoute(t, stickyExperiment(splitA, 5), waiting)
	exp := h.wantReason("no room", splitA, reasonTrafficConfigError)
	if msg := trafficCondition(exp).Message; !strings.Contains(msg, "only 4 of the 5 user buckets") {
		t.Errorf("message = %s", msg)
	}
	if exp.Status.Buckets != nil {
		t.Errorf("the refused experiment owns %v", exp.Status.Buckets)
	}
}

// TestStickyRecord checks that the record is readable by its JSON names, which a
// later release has to keep.
func TestStickyRecord(t *testing.T) {
	exp := stickyExperiment(selectFirst, 1)
	exp.Status.Buckets = []int32{7}
	route := routeOf(pathRule("/", prodRef(prodWeb, nil)))
	mustApply(t, route, exp)
	var rec struct {
		Splits []map[string]any `json:"splits"`
	}
	if err := json.Unmarshal([]byte(route.Annotations[annotationSplit]), &rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Splits) != 1 || rec.Splits[0]["byUser"] != true || fmt.Sprint(rec.Splits[0]["buckets"]) != "[7]" {
		t.Errorf("record = %s", route.Annotations[annotationSplit])
	}
}
