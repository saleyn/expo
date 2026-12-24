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

package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestValidateModeRules(t *testing.T) {
	ttl := "5d"
	tp20 := int32(20)
	tp10 := experimentalv1.DefaultTrafficPercent

	tests := []struct {
		name     string
		exp      experimentalv1.Experiment
		mode     string
		wantSubs []string
	}{
		{name: "unset mode has no rule violations", mode: ""},
		{name: "invalid mode is an error", mode: "hybrid", wantSubs: []string{"spec.mode must be synced or dynamic"}},
		{
			name:     "synced ttl is a warning",
			exp:      experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{TTL: &ttl}},
			mode:     modeSynced,
			wantSubs: []string{warningPrefix + "spec.ttl is ignored"},
		},
		{
			name:     "synced non-default trafficPercent is a warning",
			exp:      experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{TrafficPercent: &tp20}},
			mode:     modeSynced,
			wantSubs: []string{warningPrefix + "spec.trafficPercent is static"},
		},
		{
			name:     "synced experimentGroup is a warning",
			exp:      experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{ExperimentGroup: new("checkout-v2")}},
			mode:     modeSynced,
			wantSubs: []string{warningPrefix + "spec.experimentGroup is ignored in synced mode"},
		},
		{
			name: "dynamic experimentGroup is silent",
			exp:  experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{ExperimentGroup: new("checkout-v2")}},
			mode: modeDynamic,
		},
		{
			name: "synced default trafficPercent is silent",
			exp:  experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{TrafficPercent: &tp10}},
			mode: modeSynced,
		},
		{
			name: "dynamic mode accepts ttl and trafficPercent",
			exp:  experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{TTL: &ttl, TrafficPercent: &tp20}},
			mode: modeDynamic,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := validateModeRules(&tt.exp, tt.mode)
			if len(issues) != len(tt.wantSubs) {
				t.Fatalf("issues = %v, want %d matching %v", issues, len(tt.wantSubs), tt.wantSubs)
			}
			for i, sub := range tt.wantSubs {
				if !strings.Contains(issues[i], sub) {
					t.Errorf("issue %q does not contain %q", issues[i], sub)
				}
			}
		})
	}
}

func TestFormatIssue(t *testing.T) {
	if got := formatIssue("exp-a", "spec.branch is required"); got != "exp-a: spec.branch is required" {
		t.Errorf("error label = %q", got)
	}
	if got := formatIssue("exp-a", warningPrefix+"ttl ignored"); got != warningPrefix+"exp-a: ttl ignored" {
		t.Errorf("warning label = %q", got)
	}
}

func TestErrorIssuesExcludesWarnings(t *testing.T) {
	got := errorIssues([]string{"bad", warningPrefix + "just a warning", "also bad"})
	if len(got) != 2 || got[0] != "bad" || got[1] != "also bad" {
		t.Errorf("errorIssues = %v", got)
	}
}

func TestMapToExperimentDefaultsAndOverrides(t *testing.T) {
	t.Run("global defaults apply", func(t *testing.T) {
		exp, issues := mapToExperiment(map[string]any{testKeyName: "a", "branch": "feature/a"}, modeDynamic)
		if len(issues) != 0 {
			t.Errorf("unexpected issues: %v", issues)
		}
		if exp.Name != "experiment-dyn-a" || exp.Spec.Branch != "feature/a" {
			t.Errorf("name/branch not mapped: %+v", exp)
		}
		if exp.Labels["_mode"] != modeDynamic {
			t.Errorf("mode marker = %q, want dynamic", exp.Labels["_mode"])
		}
		if exp.Spec.WorkloadType != defaultWorkloadType {
			t.Errorf("workloadType = %q, want %q", exp.Spec.WorkloadType, defaultWorkloadType)
		}
		if exp.Spec.Traffic != "none" {
			t.Errorf("traffic = %q, want none", exp.Spec.Traffic)
		}
		if exp.Spec.TrafficPercent != nil || *exp.Spec.Replicas != 1 {
			t.Errorf("trafficPercent/replicas defaults wrong: %v/%d (trafficPercent stays unset outside split mode)",
				exp.Spec.TrafficPercent, *exp.Spec.Replicas)
		}
		if exp.Spec.Host != nil || exp.Spec.TTL != nil {
			t.Error("host and ttl should stay unset when absent")
		}
	})

	t.Run("experiment overrides win over globals", func(t *testing.T) {
		exp, _ := mapToExperiment(map[string]any{
			testKeyName:      "b",
			keyMode:          modeSynced,
			"workloadType":   globalsTestWorkload,
			"traffic":        "split",
			"trafficPercent": float64(25),
			keyReplicas:      float64(3),
			"host":           "b.example.com",
			"ttl":            "2d",
		}, modeDynamic)
		if exp.Labels["_mode"] != modeSynced {
			t.Errorf("mode override not applied: %q", exp.Labels["_mode"])
		}
		if exp.Name != "experiment-syn-b" {
			t.Errorf("synced mode should render experiment-syn-b, got %q", exp.Name)
		}
		if string(exp.Spec.WorkloadType) != "StatefulSet" || string(exp.Spec.Traffic) != "split" {
			t.Errorf("workloadType/traffic overrides not applied: %+v", exp.Spec)
		}
		if *exp.Spec.TrafficPercent != 25 || *exp.Spec.Replicas != 3 {
			t.Errorf("numeric overrides not applied: %d/%d", *exp.Spec.TrafficPercent, *exp.Spec.Replicas)
		}
		if *exp.Spec.Host != "b.example.com" || *exp.Spec.TTL != "2d" {
			t.Errorf("host/ttl not applied: %v/%v", exp.Spec.Host, exp.Spec.TTL)
		}
	})

	t.Run("empty global mode defaults to dynamic", func(t *testing.T) {
		exp, _ := mapToExperiment(map[string]any{testKeyName: "c"}, "")
		if exp.Labels["_mode"] != modeDynamic || exp.Name != "experiment-dyn-c" {
			t.Errorf("mode = %q name = %q, want dynamic experiment-dyn-c", exp.Labels["_mode"], exp.Name)
		}
	})

	t.Run("prefixed names are rejected", func(t *testing.T) {
		exp, issues := mapToExperiment(map[string]any{testKeyName: "experiment-dyn-d"}, modeDynamic)
		if len(issues) != 1 || !strings.Contains(issues[0],
			"must not include the experiment-dyn- or experiment-syn- prefix") {
			t.Errorf("issues = %v, want one prefix error", issues)
		}
		if exp.Name != "experiment-dyn-d" {
			t.Errorf("a rejected name should be kept as written, got %q", exp.Name)
		}
	})
}

func TestExperimentModeMarkerIsRemoved(t *testing.T) {
	exp := &experimentalv1.Experiment{}
	if got := experimentMode(exp); got != modeDynamic {
		t.Errorf("no marker: mode = %q, want dynamic", got)
	}

	exp = &experimentalv1.Experiment{}
	exp.Labels = map[string]string{"_mode": modeSynced, "keep": "kept"}
	if got := experimentMode(exp); got != modeSynced {
		t.Errorf("marker: mode = %q, want synced", got)
	}
	if _, ok := exp.Labels["_mode"]; ok {
		t.Error("_mode marker should be removed from labels")
	}
	if exp.Labels["keep"] != "kept" {
		t.Error("other labels must be kept")
	}
}

func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestLintFileHelmValuesGlobalMode(t *testing.T) {
	path := writeTempYAML(t, `
globals:
  mode: dynamic
experiments:
  - name: ok
    branch: feature/ok
  - name: experiment-dyn-bad
    branch: feature/bad
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 2 {
		t.Errorf("docs = %d, want 2", docs)
	}
	if len(issues) == 0 {
		t.Fatal("expected a prefix issue for experiment-dyn-bad")
	}
	for _, issue := range issues {
		if !strings.Contains(issue, "must not include the experiment-dyn- or experiment-syn- prefix") {
			t.Errorf("unexpected issue: %q", issue)
		}
	}
}

func TestLintFileDirectArrayAndUnlabelledExperiment(t *testing.T) {
	// Neither name nor branch, so no name can be derived and the entry is
	// labelled by its position.
	path := writeTempYAML(t, `
- mode: dynamic
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 1 {
		t.Errorf("docs = %d, want 1", docs)
	}
	found := false
	for _, issue := range issues {
		if strings.HasPrefix(issue, "experiment 1: ") {
			found = true
		}
	}
	if !found {
		t.Errorf("unnamed experiment should be labelled 'experiment 1', got %v", issues)
	}
}

func TestLintFileNativeCRAndUnrelatedDocument(t *testing.T) {
	path := writeTempYAML(t, `
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-native
spec:
  branch: feature/native
  workloadType: Deployment
  traffic: none
---
foo: bar
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 1 {
		t.Errorf("docs = %d, want 1 (the unrelated document is not an experiment)", docs)
	}
	if len(errorIssues(issues)) != 0 {
		t.Errorf("valid native CR reported errors: %v", issues)
	}
}

func TestLintFileErrors(t *testing.T) {
	if _, _, err := lintFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file should return an error")
	}

	path := writeTempYAML(t, "key: [unclosed\n")
	if _, _, err := lintFile(path); err == nil {
		t.Error("malformed YAML should return an error")
	}
}

func TestLintFileDerivesNameFromBranch(t *testing.T) {
	path := writeTempYAML(t, `
experiments:
  - branch: feature/checkout-v2
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 1 || len(errorIssues(issues)) != 0 {
		t.Fatalf("an entry with only a branch should be valid, got docs=%d issues=%v", docs, issues)
	}
}

func TestLintFileShortSingleExperiment(t *testing.T) {
	path := writeTempYAML(t, `
branch: feature/checkout-v2
traffic: split
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 1 {
		t.Fatalf("a short file holds one experiment, got docs=%d", docs)
	}
	if !hasIssueContaining(issues, "experiment-dyn-checkout-v2: spec.host is required") {
		t.Fatalf("expected a host error labelled with the dynamic name, got %v", issues)
	}
}

func TestLintFileRejectsUnknownKeys(t *testing.T) {
	path := writeTempYAML(t, `
globals:
  registry: ghcr.io/acme/app
  containerPort: 8080
experiments:
  - branch: feature/checkout-v2
    replica: 2
  - branch: feature/ok
`)
	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 2 {
		t.Fatalf("expected 2 experiments, got docs=%d", docs)
	}
	if !hasIssueContaining(issues, `experiment-dyn-checkout-v2: unknown key "replica"`) {
		t.Fatalf("expected an unknown key error, got %v", issues)
	}
	if len(issues) != 1 {
		t.Fatalf("chart-only globals keys must not be reported, got %v", issues)
	}
}

func TestLintFileRejectsMisspelledTopLevelKeys(t *testing.T) {
	cases := []struct {
		name, yaml, want string
	}{
		{"stray key beside experiments", "experiments:\n  - branch: feature/x\nglobal:\n  ttl: 3d\n",
			`unknown top-level key "global"`},
		{"experiments not a list", "experiments: feature/x\n", "experiments must be a non-empty list"},
		{"misspelled experiments", "globals:\n  ttl: 3d\nexperiment:\n  - branch: feature/x\n",
			`experiment 1: unknown key "experiment"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues, _, err := lintFile(writeTempYAML(t, tc.yaml))
			if err != nil {
				t.Fatalf("lintFile: %v", err)
			}
			if !hasIssueContaining(issues, tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, issues)
			}
		})
	}
}

func TestLintBackendSpecificFields(t *testing.T) {
	saved := experimentalv1.BackendSpecificFields
	t.Cleanup(func() {
		experimentalv1.BackendSpecificFields = saved
		lintTrafficBackend = ""
	})
	experimentalv1.BackendSpecificFields = []experimentalv1.BackendSpecificField{{
		Path:     "spec.match.cookie",
		Backends: []string{experimentalv1.TrafficBackendGateway},
		IsSet: func(spec *experimentalv1.ExperimentSpec) bool {
			return spec.Match != nil && spec.Match.Cookie != nil
		},
	}}
	path := writeTempYAML(t, `
branch: feature/cookie
traffic: split
host: api.example.com
match:
  cookie: canary
`)
	for _, tc := range []struct {
		backend, want string
		isError       bool
	}{
		{"nginx", "spec.match.cookie is not supported by the nginx traffic backend", true},
		{"gateway", "", false},
		{"", "spec.match.cookie is honored only by the gateway traffic backend", false},
	} {
		lintTrafficBackend = tc.backend
		issues, _, err := lintFile(path)
		if err != nil {
			t.Fatalf("backend %q: %v", tc.backend, err)
		}
		if tc.want == "" {
			if len(issues) != 0 {
				t.Fatalf("backend %q: expected no issue, got %v", tc.backend, issues)
			}
			continue
		}
		if !hasIssueContaining(issues, tc.want) {
			t.Fatalf("backend %q: expected %q, got %v", tc.backend, tc.want, issues)
		}
		if got := len(errorIssues(issues)) > 0; got != tc.isError {
			t.Fatalf("backend %q: error=%v, want %v (%v)", tc.backend, got, tc.isError, issues)
		}
	}
}

func TestLintRejectsUnknownTrafficBackend(t *testing.T) {
	t.Cleanup(func() { lintTrafficBackend = "" })
	cmd := NewLintCmd()
	cmd.SetArgs([]string{"--traffic-backend", "istio", writeTempYAML(t, "branch: feature/x\n")})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), `unknown traffic backend "istio"`) {
		t.Fatalf("expected an unknown backend error, got %v", err)
	}
}
