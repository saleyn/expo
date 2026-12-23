/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package cmd

import (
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

	t.Run("empty global mode defaults to synced", func(t *testing.T) {
		exp, _ := mapToExperiment(map[string]any{testKeyName: "c"}, "")
		if exp.Labels["_mode"] != modeSynced || exp.Name != "experiment-syn-c" {
			t.Errorf("mode = %q name = %q, want synced experiment-syn-c", exp.Labels["_mode"], exp.Name)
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
	path := writeTempYAML(t, `
- branch: feature/x
  mode: dynamic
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
