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

package v1

import (
	"slices"
	"strings"
	"testing"
)

func TestClusterNameRegistry(t *testing.T) {
	t.Cleanup(func() { SetValidClusterNames(nil) })

	SetValidClusterNames(nil)
	if !IsValidClusterName("anything") {
		t.Error("with no clusters configured, every name should be accepted")
	}
	if got := GetValidClusterNames(); len(got) != 0 {
		t.Errorf("GetValidClusterNames() = %v, want empty", got)
	}

	SetValidClusterNames([]string{testClusterStagingEU, "prod-us"})
	if !IsValidClusterName(testClusterStagingEU) || !IsValidClusterName("prod-us") {
		t.Error("configured clusters should be accepted")
	}
	if IsValidClusterName("unknown") {
		t.Error("unconfigured cluster should be rejected")
	}

	names := GetValidClusterNames()
	slices.Sort(names)
	if !slices.Equal(names, []string{"prod-us", testClusterStagingEU}) {
		t.Errorf("GetValidClusterNames() = %v", names)
	}

	// Setting the list replaces the previous one rather than merging.
	SetValidClusterNames([]string{"dev"})
	if IsValidClusterName(testClusterStagingEU) {
		t.Error("previous cluster should be removed when the list is replaced")
	}
}

func TestValidateBaselineSelector(t *testing.T) {
	tests := []struct {
		name     string
		selector map[string]string
		wantErr  bool
	}{
		{name: "empty selector is valid", selector: map[string]string{}, wantErr: false},
		{name: "nil selector is valid", selector: nil, wantErr: false},
		{name: "well-formed label", selector: map[string]string{"app": "my-app"}, wantErr: false},
		{name: "dotted and dashed key", selector: map[string]string{"app.kubernetes.io-name": "web_1"}, wantErr: false},
		{name: "empty key", selector: map[string]string{"": "v"}, wantErr: true},
		{name: "empty value", selector: map[string]string{"k": ""}, wantErr: true},
		{name: "key starting with dash", selector: map[string]string{"-bad": "v"}, wantErr: true},
		{name: "value with space", selector: map[string]string{"k": "has space"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateBaselineSelector(tt.selector)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateBaselineSelector(%v) error = %v, wantErr %v", tt.selector, err, tt.wantErr)
			}
		})
	}
}

// simulateGatewayOnlyCookie registers match.cookie as a field only the gateway
// backend honors, for the length of a test. No real field is backend-specific yet.
func simulateGatewayOnlyCookie(t *testing.T) {
	t.Helper()
	saved := BackendSpecificFields
	t.Cleanup(func() { BackendSpecificFields = saved })
	BackendSpecificFields = []BackendSpecificField{{
		Path:     "spec.match.cookie",
		Backends: []string{TrafficBackendGateway},
		IsSet:    func(spec *ExperimentSpec) bool { return spec.Match != nil && spec.Match.Cookie != nil },
	}}
}

func TestUnsupportedSplitFields(t *testing.T) {
	cookie := "canary"
	split := &ExperimentSpec{Traffic: TrafficModeSplit, Match: &TrafficMatch{Cookie: &cookie}}

	if got := UnsupportedSplitFields(split, TrafficBackendNginx); len(got) != 0 {
		t.Fatalf("no field is backend-specific today, got %v", got)
	}

	simulateGatewayOnlyCookie(t)
	cases := []struct {
		name, backend, want string
		spec                *ExperimentSpec
	}{
		{"rejected under nginx", TrafficBackendNginx,
			"spec.match.cookie is not supported by the nginx traffic backend (supported by: gateway)", split},
		{"accepted under gateway", TrafficBackendGateway, "", split},
		{"unknown backend reports it", "", "spec.match.cookie is honored only by the gateway traffic backend", split},
		{"ignored outside split", TrafficBackendNginx, "",
			&ExperimentSpec{Traffic: TrafficModeNone, Match: split.Match}},
		{"unset field passes", TrafficBackendNginx, "", &ExperimentSpec{Traffic: TrafficModeSplit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := UnsupportedSplitFields(tc.spec, tc.backend)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("expected no message, got %v", got)
				}
				return
			}
			if !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
		})
	}
}

func TestTrafficBackendRegistry(t *testing.T) {
	t.Cleanup(func() { SetTrafficBackend("") })
	SetTrafficBackend(TrafficBackendGateway)
	if got := GetTrafficBackend(); got != TrafficBackendGateway {
		t.Fatalf("GetTrafficBackend() = %q", got)
	}
}

// TestExperimentGroupIsGatewayOnly checks the divergence guard for
// experimentGroup: nginx rejects it on a split experiment, gateway accepts it,
// and an experiment that sets no group passes under either backend.
func TestExperimentGroupIsGatewayOnly(t *testing.T) {
	group := "checkout-v2"
	grouped := &ExperimentSpec{Traffic: TrafficModeSplit, ExperimentGroup: &group}

	cases := []struct {
		name, backend, want string
		spec                *ExperimentSpec
	}{
		{"rejected under nginx", TrafficBackendNginx,
			"spec.experimentGroup is not supported by the nginx traffic backend (supported by: gateway)", grouped},
		{"accepted under gateway", TrafficBackendGateway, "", grouped},
		{"unset group passes under nginx", TrafficBackendNginx, "",
			&ExperimentSpec{Traffic: TrafficModeSplit}},
		{"empty group passes under nginx", TrafficBackendNginx, "",
			&ExperimentSpec{Traffic: TrafficModeSplit, ExperimentGroup: new("")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := UnsupportedSplitFields(tc.spec, tc.backend)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("expected no message, got %v", got)
				}
				return
			}
			if !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
		})
	}
}

// TestGroupNeedsEdgeIsolation checks that a grouped split spec is rejected
// unless the manager runs with --group-edge-isolation, and that specs without
// a group, or outside split mode, pass either way.
func TestGroupNeedsEdgeIsolation(t *testing.T) {
	grouped := &ExperimentSpec{Traffic: TrafficModeSplit, ExperimentGroup: new("checkout-v2")}
	if msg := GroupNeedsEdgeIsolation(grouped, false); msg == "" ||
		!strings.Contains(msg, "--group-edge-isolation") {
		t.Fatalf("flag off: message = %q, want one naming the flag", msg)
	}
	if msg := GroupNeedsEdgeIsolation(grouped, true); msg != "" {
		t.Fatalf("flag on: unexpected message %q", msg)
	}
	plain := &ExperimentSpec{Traffic: TrafficModeSplit}
	if msg := GroupNeedsEdgeIsolation(plain, false); msg != "" {
		t.Fatalf("no group: unexpected message %q", msg)
	}
	emptyGroup := &ExperimentSpec{Traffic: TrafficModeSplit, ExperimentGroup: new("")}
	if msg := GroupNeedsEdgeIsolation(emptyGroup, false); msg != "" {
		t.Fatalf("empty group: unexpected message %q", msg)
	}
	noneMode := &ExperimentSpec{Traffic: TrafficModeNone, ExperimentGroup: new("checkout-v2")}
	if msg := GroupNeedsEdgeIsolation(noneMode, false); msg != "" {
		t.Fatalf("traffic none: unexpected message %q", msg)
	}
}

// TestSelectByHeaderIsGatewayOnly checks that selectByHeader is off by default,
// and that a split experiment can set it only on the gateway backend.
func TestSelectByHeaderIsGatewayOnly(t *testing.T) {
	spec := &ExperimentSpec{Traffic: TrafficModeSplit}
	if got := UnsupportedSplitFields(spec, TrafficBackendNginx); spec.SelectByHeader || len(got) != 0 {
		t.Fatalf("default: selectByHeader=%v, messages %v", spec.SelectByHeader, got)
	}
	spec.SelectByHeader = true
	want := []string{"spec.selectByHeader is not supported by the nginx traffic backend (supported by: gateway)"}
	if got := UnsupportedSplitFields(spec, TrafficBackendNginx); !slices.Equal(got, want) {
		t.Errorf("nginx: got %v, want %v", got, want)
	}
	if got := UnsupportedSplitFields(spec, TrafficBackendGateway); len(got) != 0 {
		t.Errorf("gateway: got %v", got)
	}
}

func TestSelectionNames(t *testing.T) {
	for name, want := range map[string][]string{
		"experiment-dyn-cart": {"experiment-dyn-cart", "cart"},
		"other":               {"other"},
		DynamicNamePrefix:     {DynamicNamePrefix},
	} {
		if got := SelectionNames(name); !slices.Equal(got, want) {
			t.Errorf("SelectionNames(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSelectionNameReserved(t *testing.T) {
	exp := &Experiment{Spec: ExperimentSpec{Traffic: TrafficModeSplit, SelectByHeader: true}}
	exp.Name = "experiment-dyn-production"
	if got := SelectionNameReserved(exp); !strings.Contains(got, "spec.selectByHeader") {
		t.Errorf("the reserved name: message = %q", got)
	}
	exp.Name = "experiment-dyn-production-v2"
	if got := SelectionNameReserved(exp); got != "" {
		t.Errorf("a longer name: message = %q", got)
	}
	exp.Name, exp.Spec.SelectByHeader = "experiment-dyn-production", false
	if got := SelectionNameReserved(exp); got != "" {
		t.Errorf("without the field: message = %q", got)
	}
}

// TestSplitByUserIsGatewayOnly checks that only splitBy: user needs the gateway
// backend, and only in split mode.
func TestSplitByUserIsGatewayOnly(t *testing.T) {
	for _, tc := range []struct {
		traffic TrafficMode
		splitBy SplitBy
		byUser  bool
	}{
		{TrafficModeSplit, "", false},
		{TrafficModeSplit, SplitByRequest, false},
		{TrafficModeSplit, SplitByUser, true},
		{TrafficModeNone, SplitByUser, false},
	} {
		spec := &ExperimentSpec{Traffic: tc.traffic, SplitBy: tc.splitBy}
		if got := SplitsByUser(spec); got != tc.byUser {
			t.Errorf("%s, %q: SplitsByUser = %v", tc.traffic, tc.splitBy, got)
		}
		msgs := UnsupportedSplitFields(spec, TrafficBackendNginx)
		if tc.byUser != (len(msgs) == 1 && strings.Contains(msgs[0], "spec.splitBy")) {
			t.Errorf("%s, %q on nginx: messages = %v", tc.traffic, tc.splitBy, msgs)
		}
		if msgs := UnsupportedSplitFields(spec, TrafficBackendGateway); len(msgs) != 0 {
			t.Errorf("%s, %q on gateway: messages = %v", tc.traffic, tc.splitBy, msgs)
		}
	}
}

// TestExternalRouterRefusesRoutingRules checks that an external router accepts
// none of the fields that choose a side, on any backend, and that match alone
// is still fine everywhere.
func TestExternalRouterRefusesRoutingRules(t *testing.T) {
	group := "shop"
	backends := []string{"", TrafficBackendNginx, TrafficBackendGateway}
	for path, spec := range map[string]ExperimentSpec{
		"spec.match":           {Match: &TrafficMatch{}},
		"spec.splitBy: user":   {SplitBy: SplitByUser},
		"spec.selectByHeader":  {SelectByHeader: true},
		"spec.experimentGroup": {ExperimentGroup: &group},
	} {
		spec.Traffic, spec.Router = TrafficModeSplit, RouterExternal
		for _, backend := range backends {
			msgs := UnsupportedSplitFields(&spec, backend)
			if len(msgs) != 1 || !strings.Contains(msgs[0], path) || !strings.Contains(msgs[0], "external router") {
				t.Errorf("%s on %q: messages = %v", path, backend, msgs)
			}
		}
	}
	for _, backend := range backends {
		plain := &ExperimentSpec{Traffic: TrafficModeSplit, Router: RouterExternal, SplitBy: SplitByRequest}
		if msgs := UnsupportedSplitFields(plain, backend); len(msgs) != 0 {
			t.Errorf("no rule on %q: messages = %v", backend, msgs)
		}
		match := &ExperimentSpec{Traffic: TrafficModeSplit, Match: &TrafficMatch{}}
		if msgs := UnsupportedSplitFields(match, backend); len(msgs) != 0 {
			t.Errorf("match without an external router on %q: messages = %v", backend, msgs)
		}
	}
	if RoutedExternally(&ExperimentSpec{Traffic: TrafficModeNone, Router: RouterExternal}) {
		t.Error("an experiment without a split is not routed at all")
	}
}
