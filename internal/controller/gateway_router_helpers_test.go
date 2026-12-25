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
	"testing"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestReadSplitRecordRejectsBadJSON(t *testing.T) {
	route := &gatewayv1.HTTPRoute{}
	route.Annotations = map[string]string{annotationSplit: "{not json"}
	if rec := readSplitRecord(route); rec != nil {
		t.Errorf("readSplitRecord() = %+v for bad JSON, want nil", rec)
	}
}

func TestExperimentRefIndexMatchesOnlyTheService(t *testing.T) {
	svc := gatewayv1.ObjectName("exp-svc")
	other := gatewayv1.Group("example.com")
	kind := gatewayv1.Kind("Deployment")
	ns := gatewayv1.Namespace("elsewhere")
	refs := make([]gatewayv1.HTTPBackendRef, 0, 5)
	refs = append(refs,
		gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{Name: testProdCluster}}},
		gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{Name: svc, Group: &other}}},
		gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{Name: svc, Kind: &kind}}},
		gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{Name: svc, Namespace: &ns}}},
	)
	if got := experimentRefIndex(refs, "exp-svc", "production"); got != -1 {
		t.Errorf("experimentRefIndex() = %d, want -1 for refs that name another group, kind or namespace", got)
	}
	refs = append(refs, gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
		BackendObjectReference: gatewayv1.BackendObjectReference{Name: svc},
	}})
	if got := experimentRefIndex(refs, "exp-svc", "production"); got != 4 {
		t.Errorf("experimentRefIndex() = %d, want 4", got)
	}
}

func TestIsRefStripFilterRequiresExactlyTheStrip(t *testing.T) {
	if isRefStripFilter(gatewayv1.HTTPRouteFilter{Type: gatewayv1.HTTPRouteFilterURLRewrite}) {
		t.Error("a URL rewrite filter is not a strip")
	}
	withSet := refStripFilter()
	withSet.RequestHeaderModifier.Set = []gatewayv1.HTTPHeader{{Name: "x-other", Value: "1"}}
	if isRefStripFilter(withSet) {
		t.Error("a strip that also sets a header is not the strip")
	}
	if !isRefStripFilter(refStripFilter()) {
		t.Error("refStripFilter() is not recognized as the strip")
	}
}

func TestStripsTagNeedsBothNames(t *testing.T) {
	onlyGroup := gatewayv1.HTTPRouteRule{Filters: []gatewayv1.HTTPRouteFilter{{
		Type:                  gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Remove: []string{groupHeader}},
	}}}
	if stripsTag(onlyGroup) {
		t.Error("a rule that removes only the group header strips the tag")
	}
	noModifier := gatewayv1.HTTPRouteRule{Filters: []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterURLRewrite,
	}}}
	if stripsTag(noModifier) {
		t.Error("a rule without a header modifier strips the tag")
	}
}

func TestMatchRuleRejectsTooManyMatches(t *testing.T) {
	rule := &gatewayv1.HTTPRouteRule{}
	for range maxRuleMatches + 1 {
		rule.Matches = append(rule.Matches, gatewayv1.HTTPRouteMatch{})
	}
	extra := gatewayv1.HTTPHeaderMatch{Name: groupHeader, Value: "g"}
	if _, err := matchRule("route", 0, rule, []gatewayv1.HTTPHeaderMatch{extra}, "expo-x-", "x-svc", nil); err == nil {
		t.Fatal("matchRule() accepted more matches than Gateway API allows")
	}
}

func TestApplyTagRulesFailsWithoutBackendRules(t *testing.T) {
	group := "checkout"
	exp := &experimentalv1.Experiment{}
	exp.Name = "experiment-dyn-checkout"
	exp.Spec.ExperimentGroup = &group
	route := &gatewayv1.HTTPRoute{}
	route.Spec.Rules = []gatewayv1.HTTPRouteRule{{}} // a rule with no backends
	if err := applyTagRules(route, exp); err == nil {
		t.Fatal("applyTagRules() succeeded on a route with no backend rules")
	}
}

func TestApplyTagRulesRejectsTooManyRules(t *testing.T) {
	group := "checkout"
	exp := &experimentalv1.Experiment{}
	exp.Name = "experiment-dyn-checkout"
	exp.Spec.ExperimentGroup = &group
	route := &gatewayv1.HTTPRoute{}
	for range 10 {
		route.Spec.Rules = append(route.Spec.Rules, gatewayv1.HTTPRouteRule{
			BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: gatewayv1.BackendRef{
				BackendObjectReference: gatewayv1.BackendObjectReference{Name: testProdCluster},
			}}},
		})
	}
	if err := applyTagRules(route, exp); err == nil {
		t.Fatal("applyTagRules() accepted a route that exceeds the rule limit")
	}
}
