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
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/equality"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	prodWeb       = "web"      // The Service of production.
	shortSecond   = "second"   // The short name of the second experiment.
	betaUser      = "yes"      // The value of the X-Beta header.
	platformValue = "platform" // A header value that the platform set.
)

// pickRule returns the rule that serves a request for path with headers, by the
// precedence of Gateway API: the longest path prefix, then the most header
// matches, then the first in the route. It supports what the tests use.
func pickRule(route *gatewayv1.HTTPRoute, path string, headers map[string]string) *gatewayv1.HTTPRouteRule {
	var best *gatewayv1.HTTPRouteRule
	var bestRank [2]int
	for i := range route.Spec.Rules {
		rule := &route.Spec.Rules[i]
		matches := rule.Matches
		if len(matches) == 0 {
			matches = []gatewayv1.HTTPRouteMatch{{}}
		}
		for _, m := range matches {
			prefix := "/"
			if m.Path != nil {
				prefix = *m.Path.Value
			}
			if !strings.HasPrefix(path, prefix) || slices.ContainsFunc(m.Headers, func(h gatewayv1.HTTPHeaderMatch) bool {
				value, ok := headers[strings.ToLower(string(h.Name))]
				if h.Type != nil && *h.Type == gatewayv1.HeaderMatchRegularExpression {
					return !ok || !regexp.MustCompile("^(?:"+h.Value+")$").MatchString(value)
				}
				return !ok || value != h.Value
			}) {
				continue
			}
			rank := [2]int{len(prefix), len(m.Headers)}
			if best == nil || cmp.Or(cmp.Compare(rank[0], bestRank[0]), cmp.Compare(rank[1], bestRank[1])) > 0 {
				best, bestRank = rule, rank
			}
		}
	}
	return best
}

// servedBy describes who serves the requests of rule: its backends with a weight.
func servedBy(rule *gatewayv1.HTTPRouteRule) string {
	var names []string
	for _, ref := range rule.BackendRefs {
		if weightOf(ref) > 0 {
			names = append(names, string(ref.Name))
		}
	}
	return strings.Join(names, "+")
}

// servedByValue returns the x-expo-served-by header that rule sets, or "".
func servedByValue(rule *gatewayv1.HTTPRouteRule) string {
	for _, f := range rule.Filters {
		if f.ResponseHeaderModifier == nil {
			continue
		}
		for _, h := range f.ResponseHeaderModifier.Set {
			if h.Name == servedByHeader {
				return h.Value
			}
		}
	}
	return ""
}

const (
	selectFirst  = "experiment-dyn-first"
	selectSecond = "experiment-dyn-second"
)

func routeOf(rules ...gatewayv1.HTTPRouteRule) *gatewayv1.HTTPRoute {
	return &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: rules}}
}

func mustApply(t *testing.T, route *gatewayv1.HTTPRoute, exps ...*experimentalv1.Experiment) {
	t.Helper()
	for _, exp := range exps {
		if err := applySplit(route, exp); err != nil {
			t.Fatalf("%s: %v", exp.Name, err)
		}
	}
}

func TestSelectByHeader(t *testing.T) {
	first := splitExperiment(selectFirst, statusHost, 10)
	first.Spec.Match = &experimentalv1.TrafficMatch{Header: &experimentalv1.HeaderMatch{Name: "X-Beta", Value: betaUser}}
	second := splitExperiment(selectSecond, statusHost, 0)
	second.Spec.SelectByHeader = true
	route := routeOf(pathRule("/", prodRef(prodWeb, nil)), pathRule("/api", prodRef("api", new(int32(3)))))
	platform := route.DeepCopy()
	mustApply(t, route, first, second)

	firstSvc, secondSvc := selectFirst+"-svc", selectSecond+"-svc"
	for _, tc := range []struct {
		name, path, choose, beta string
		want, header             string
	}{
		{name: "short name", path: "/", choose: shortSecond, want: secondSvc, header: selectSecond},
		{name: "full name", path: "/", choose: selectSecond, want: secondSvc, header: selectSecond},
		{name: "on another path", path: "/api/v1", choose: shortSecond, want: secondSvc, header: selectSecond},
		{name: "no name", path: "/", want: "web+" + firstSvc},
		{name: "one that did not opt in", path: "/", choose: "first", want: "web+" + firstSvc},
		{name: "unknown name", path: "/api", choose: "typo", want: "api+" + firstSvc},
		{name: "name in another case", path: "/", choose: "Second", want: "web+" + firstSvc},
		{name: experimentalv1.SelectProduction, path: "/", choose: experimentalv1.SelectProduction, want: prodWeb, header: experimentalv1.SelectProduction},
		{name: "production on another path", path: "/api", choose: experimentalv1.SelectProduction, want: "api", header: experimentalv1.SelectProduction},
		{name: "match alone", path: "/", beta: betaUser, want: firstSvc},
		{name: "name before match", path: "/", choose: shortSecond, beta: betaUser, want: secondSvc, header: selectSecond},
		{name: "production before match", path: "/", choose: experimentalv1.SelectProduction, beta: betaUser, want: prodWeb, header: experimentalv1.SelectProduction},
	} {
		headers := map[string]string{}
		if tc.choose != "" {
			headers[selectHeader] = tc.choose
		}
		if tc.beta != "" {
			headers["x-beta"] = tc.beta
		}
		rule := pickRule(route, tc.path, headers)
		if got := servedBy(rule); got != tc.want {
			t.Errorf("%s: served by %q, want %q", tc.name, got, tc.want)
		}
		if got := servedByValue(rule); got != tc.header {
			t.Errorf("%s: %s = %q, want %q", tc.name, servedByHeader, got, tc.header)
		}
	}

	// A second pass changes nothing, and each cleanup removes only its own part.
	settled := route.DeepCopy()
	mustApply(t, route, first)
	if !equality.Semantic.DeepEqual(route, settled) {
		t.Error("a pass without a change wrote the route")
	}
	stripSplit(route, second)
	if rule := pickRule(route, "/", map[string]string{selectHeader: experimentalv1.SelectProduction}); servedByValue(rule) != "" {
		t.Error("production can still be chosen without an experiment that allows a choice")
	}
	stripSplit(route, first)
	if !equality.Semantic.DeepEqual(route.Spec, platform.Spec) {
		t.Errorf("the route is not restored: %+v", route.Spec.Rules)
	}
}

func TestSelectByHeaderReservedName(t *testing.T) {
	exp := splitExperiment("experiment-dyn-production", statusHost, 0)
	exp.Spec.SelectByHeader = true
	err := (&gatewayRouter{r: &ExperimentReconciler{}}).ReconcileSplit(t.Context(), exp)
	if !isConfigError(err) || !strings.Contains(err.Error(), experimentalv1.SelectProduction) {
		t.Fatalf("error = %v, want a configuration error about the reserved name", err)
	}
}

// TestSelectExtendsResponseFilter checks a production rule that changes response
// headers itself. Gateway API allows one such filter per rule.
func TestSelectExtendsResponseFilter(t *testing.T) {
	rule := pathRule("/", prodRef(prodWeb, nil))
	rule.Filters = []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
		ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{Set: []gatewayv1.HTTPHeader{
			{Name: "X-Frame-Options", Value: "DENY"}, {Name: "X-Expo-Served-By", Value: platformValue},
		}},
	}}
	exp := splitExperiment(selectFirst, statusHost, 0)
	exp.Spec.SelectByHeader = true
	route := routeOf(rule)
	mustApply(t, route, exp)

	picked := pickRule(route, "/", map[string]string{selectHeader: "first"})
	if len(picked.Filters) != 1 || len(picked.Filters[0].ResponseHeaderModifier.Set) != 2 ||
		servedByValue(picked) != selectFirst {
		t.Errorf("filters = %+v, want the platform's one with the header replaced", picked.Filters)
	}
	if got := route.Spec.Rules[0].Filters[0].ResponseHeaderModifier.Set; got[1].Value != platformValue {
		t.Errorf("the production rule's filter changed: %+v", got)
	}
}

// TestAddedRulesMerge checks that an experiment adds one rule for production
// rules with equal settings, and separate ones where the settings differ.
func TestAddedRulesMerge(t *testing.T) {
	exps := make([]*experimentalv1.Experiment, 0, 3)
	for i := range 3 {
		exp := splitExperiment(fmt.Sprintf("experiment-dyn-e%d", i), statusHost, 5)
		exp.Spec.SelectByHeader = true
		exp.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new(fmt.Sprintf("e%d", i))}
		exps = append(exps, exp)
	}
	rules := make([]gatewayv1.HTTPRouteRule, 0, 5)
	for i := range 5 {
		rules = append(rules, pathRule(fmt.Sprintf("/p%d", i), prodRef(fmt.Sprintf("svc%d", i), nil)))
	}
	route := routeOf(rules...)
	mustApply(t, route, exps...)
	if got := len(route.Spec.Rules); got != 5+5+3+3 {
		t.Errorf("the route has %d rules, want 16", got)
	}
	for i := range 5 {
		rule := pickRule(route, fmt.Sprintf("/p%d/x", i), map[string]string{selectHeader: "e1"})
		if got := servedBy(rule); got != "experiment-dyn-e1-svc" {
			t.Errorf("path /p%d with a name is served by %s", i, got)
		}
	}

	// Rules with another timeout or filter keep their own copy.
	timeout := pathRule("/slow", prodRef("slow", nil))
	timeout.Timeouts = &gatewayv1.HTTPRouteTimeouts{Request: new(gatewayv1.Duration("60s"))}
	route = routeOf(pathRule("/", prodRef(prodWeb, nil)), timeout)
	mustApply(t, route, exps[0])
	if got := pickRule(route, "/slow", map[string]string{selectHeader: "e0"}); got.Timeouts == nil {
		t.Error("the copy of the slow rule lost its timeout")
	}
	if got := pickRule(route, "/", map[string]string{selectHeader: "e0"}); got.Timeouts != nil {
		t.Error("the copy of the plain rule took the other's timeout")
	}
}

// TestSelectionLimits checks both limits of Gateway API. A route that would pass
// one is unchanged, so the experiments on it keep their routing.
func TestSelectionLimits(t *testing.T) {
	first, second := splitExperiment(selectFirst, statusHost, 5), splitExperiment(selectSecond, statusHost, 5)
	second.Spec.SelectByHeader = true

	tooManyRules := make([]gatewayv1.HTTPRouteRule, 0, 8)
	for i := range 8 {
		tooManyRules = append(tooManyRules, pathRule(fmt.Sprintf("/p%d", i), prodRef(fmt.Sprintf("svc%d", i), nil)))
	}
	manyMatches := pathRule("/", prodRef(prodWeb, nil))
	for i := range 31 {
		manyMatches.Matches = append(manyMatches.Matches, pathRule(fmt.Sprintf("/m%d", i)).Matches...)
	}
	for _, tc := range []struct {
		name, want string
		rules      []gatewayv1.HTTPRouteRule
	}{
		{"rules", "would need 17 rules", tooManyRules},
		{"matches", "would need 128 matches", []gatewayv1.HTTPRouteRule{manyMatches}},
	} {
		route := routeOf(tc.rules...)
		mustApply(t, route, first)
		before := route.DeepCopy()
		if err := applySplit(route, second); !isConfigError(err) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
		if !equality.Semantic.DeepEqual(route, before) {
			t.Errorf("%s: a refused experiment changed the route", tc.name)
		}
	}
}

// TestCleanupOfUnmergedRules checks a route that an earlier release wrote, with
// one match rule per production rule.
func TestCleanupOfUnmergedRules(t *testing.T) {
	exp := splitExperiment(selectFirst, statusHost, 10)
	exp.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new("beta")}
	route := routeOf(pathRule("/", prodRef(prodWeb, nil)), pathRule("/api", prodRef("api", nil)))
	platform := route.DeepCopy()
	mustApply(t, route, exp)
	merged := route.DeepCopy()

	last := &route.Spec.Rules[len(route.Spec.Rules)-1]
	if len(last.Matches) != 2 {
		t.Fatalf("the match rule has %d matches, want both paths", len(last.Matches))
	}
	extra := *last.DeepCopy()
	last.Matches, extra.Matches = last.Matches[:1], extra.Matches[1:]
	extra.Name = new(gatewayv1.SectionName("expo-" + selectFirst + "-1"))
	route.Spec.Rules = append(route.Spec.Rules, extra)
	old := route.DeepCopy()

	mustApply(t, route, exp)
	if !equality.Semantic.DeepEqual(route, merged) {
		t.Errorf("the next pass did not merge the rules: %+v", route.Spec.Rules)
	}
	stripSplit(old, exp)
	if !equality.Semantic.DeepEqual(old.Spec, platform.Spec) {
		t.Errorf("cleanup left rules of the earlier release: %+v", old.Spec.Rules)
	}
}

var _ = Describe("Gateway rules added for experiments", func() {
	It("should be accepted by the API server, also next to a prefix rewrite and a redirect", func() {
		Expect(installHTTPRouteCRD()).To(Succeed())
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		DeferCleanup(cancel)
		router := (&ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(),
			TrafficBackend: TrafficBackendGateway, podsReady: podsAlwaysReady}).trafficRouter()

		const host = "select.example.com"
		rewrite := pathRule("/old", prodRef("api", nil))
		rewrite.Filters = []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterURLRewrite,
			URLRewrite: &gatewayv1.HTTPURLRewriteFilter{Path: &gatewayv1.HTTPPathModifier{
				Type: gatewayv1.PrefixMatchHTTPPathModifier, ReplacePrefixMatch: new("/new"),
			}},
		}}
		redirect := pathRule("/gone")
		redirect.Filters = []gatewayv1.HTTPRouteFilter{{
			Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
			RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: new(gatewayv1.PreciseHostname("example.org"))},
		}}
		before := createRoute(ctx, "select-route", host, pathRule("/", prodRef(prodWeb, nil)), rewrite, redirect)

		exp := splitExperiment("experiment-dyn-select", host, 10)
		exp.Spec.SelectByHeader = true
		exp.Spec.Match = &experimentalv1.TrafficMatch{
			Header: &experimentalv1.HeaderMatch{Name: "X-Beta", Value: betaUser}, Cookie: new("beta"),
		}
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())

		route := getRoute(ctx, "select-route")
		for _, headers := range []map[string]string{
			{selectHeader: "select"}, {selectHeader: exp.Name}, {"x-beta": betaUser}, {"cookie": "a=1; beta=always"},
		} {
			picked := pickRule(route, "/old/x", headers)
			Expect(servedBy(picked)).To(Equal(serviceNameFor(exp)), "headers %v", headers)
			Expect(picked.Filters[0].URLRewrite).NotTo(BeNil(), "the copy keeps the rewrite")
			Expect(pickRule(route, "/", headers).Filters).NotTo(ContainElement(
				HaveField("URLRewrite", Not(BeNil()))), "other paths are not rewritten")
			Expect(servedBy(pickRule(route, "/gone", headers))).To(BeEmpty(), "the redirect stays")
		}
		version := route.ResourceVersion
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "select-route").ResourceVersion).To(Equal(version), "a second pass writes nothing")

		Expect(router.CleanupSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "select-route").Spec).To(Equal(before.Spec))
	})
})
