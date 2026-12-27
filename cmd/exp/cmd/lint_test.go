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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func validExperiment() *experimentalv1.Experiment {
	return &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: "experiment-dyn-valid-test"},
		Spec: experimentalv1.ExperimentSpec{
			Branch:       testCheckoutBranch,
			WorkloadType: experimentalv1.WorkloadTypeDeployment,
		},
	}
}

func TestValidateExperiment(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*experimentalv1.Experiment)
		wantErr string // substring expected in issues; "" means no issues
	}{
		{
			name:    "valid minimal",
			mutate:  func(_ *experimentalv1.Experiment) {},
			wantErr: "",
		},
		{
			name:    "missing branch",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.Branch = "" },
			wantErr: "spec.branch is required",
		},
		{
			name:    "missing workload type",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = "" },
			wantErr: "spec.workloadType is required",
		},
		{
			name:    "bad workload type",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = "Job" },
			wantErr: "spec.workloadType must be",
		},
		{
			name:    "bad traffic mode",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.Traffic = "splitt" },
			wantErr: "spec.traffic must be",
		},
		{
			name:    "traffic percent too high",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(150)) },
			wantErr: "spec.trafficPercent must be between 0 and 100",
		},
		{
			name:    "negative replicas",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.Replicas = new(int32(-1)) },
			wantErr: "spec.replicas must be >= 0",
		},
		{
			name: "trafficPercent outside split mode is a warning",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.Traffic = experimentalv1.TrafficModeAll
				e.Spec.BaselineSelector = map[string]string{"role": "cart"}
				e.Spec.TrafficPercent = new(int32(10))
			},
			wantErr: warningPrefix + `spec.trafficPercent is ignored when spec.traffic is "all"`,
		},
		{
			name:    "trafficPercent with no traffic mode is a warning",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(5)) },
			wantErr: `spec.trafficPercent is ignored when spec.traffic is "none"`,
		},
		{
			name: "split with a header and cookie match passes",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.Traffic = experimentalv1.TrafficModeSplit
				e.Spec.Host = new("api.example.com")
				e.Spec.Match = &experimentalv1.TrafficMatch{
					Header: &experimentalv1.HeaderMatch{Name: "X-Experiment", Value: "checkout-v2"},
					Cookie: new("exp-checkout"),
				}
			},
			wantErr: "",
		},
		{
			name: "match outside split mode is a warning",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new("exp-checkout")}
			},
			wantErr: warningPrefix + `spec.match is ignored when spec.traffic is "none"`,
		},
		{
			name:    "all without baselineSelector",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.Traffic = experimentalv1.TrafficModeAll },
			wantErr: "spec.baselineSelector is required",
		},
		{
			name: "all with baselineSelector",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.Traffic = experimentalv1.TrafficModeAll
				e.Spec.BaselineSelector = map[string]string{"tier": "checkout"}
			},
			wantErr: "",
		},
		{
			name:    "split without host",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.Traffic = experimentalv1.TrafficModeSplit },
			wantErr: "spec.host is required",
		},
		{
			name: "split with host",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.Traffic = experimentalv1.TrafficModeSplit
				e.Spec.Host = new("app.example.com")
			},
			wantErr: "",
		},
		{
			name:    "bad ttl",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.TTL = new(invalidTTL) },
			wantErr: "spec.ttl is invalid",
		},
		{
			name:    "good ttl days",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.TTL = new("7d") },
			wantErr: "",
		},
		{
			name:    "bad git provider",
			mutate:  func(e *experimentalv1.Experiment) { e.Spec.GitProvider = new("bitbucket") },
			wantErr: "spec.gitProvider must be",
		},
		{
			name:    "missing name",
			mutate:  func(e *experimentalv1.Experiment) { e.Name = "" },
			wantErr: "metadata.name is required",
		},
		{
			name:    "bad kind",
			mutate:  func(e *experimentalv1.Experiment) { e.Kind = "Expriment" },
			wantErr: "kind must be",
		},
		{
			name:    "bad api version",
			mutate:  func(e *experimentalv1.Experiment) { e.APIVersion = "wrong/v2" },
			wantErr: "apiVersion must be",
		},
		{
			name:    "naming convention violation",
			mutate:  func(e *experimentalv1.Experiment) { e.Name = "my-experiment" },
			wantErr: "must follow convention: experiment-dyn-*",
		},
		{
			name:    "naming convention valid",
			mutate:  func(e *experimentalv1.Experiment) { e.Name = "experiment-dyn-checkout" },
			wantErr: "",
		},
		{
			name: "baseline selector with invalid label key",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.BaselineSelector = map[string]string{"InvalidKey": "value"}
			},
			wantErr: "doesn't match Kubernetes label conventions",
		},
		{
			name: "baseline selector with valid label key",
			mutate: func(e *experimentalv1.Experiment) {
				e.Spec.BaselineSelector = map[string]string{"app": "my-app"}
			},
			wantErr: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := validExperiment()
			tt.mutate(exp)
			issues := validateExperiment(exp)

			if tt.wantErr == "" {
				if len(issues) != 0 {
					t.Errorf("expected no issues, got %v", issues)
				}
				return
			}

			found := false
			for _, issue := range issues {
				if strings.Contains(issue, tt.wantErr) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected an issue containing %q, got %v", tt.wantErr, issues)
			}
		})
	}
}

func TestValidateTTLFormat(t *testing.T) {
	tests := []struct {
		ttl     string
		wantErr bool
	}{
		{"7d", false},
		{"48h", false},
		{"30m", false},
		{"60s", false},
		{"1.5h", false},
		{"1h30m", false},
		{"2d12h", true},
		{"1e300d", true},
		{"", true},
		{invalidTTL, true},
		{"abc", true},
		{"d", true},
	}

	for _, tt := range tests {
		t.Run(tt.ttl, func(t *testing.T) {
			err := validateTTLFormat(tt.ttl)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateTTLFormat(%q): wantErr=%v, got err=%v", tt.ttl, tt.wantErr, err)
			}
		})
	}
}

func TestLintFileMultiDoc(t *testing.T) {
	content := `apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-good
spec:
  branch: feature/a
  workloadType: Deployment
---
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-broken
spec:
  branch: feature/b
  workloadType: Pod
`
	dir := t.TempDir()
	path := filepath.Join(dir, "experiments.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	issues, docs, err := lintFile(path)
	if err != nil {
		t.Fatalf("lintFile: %v", err)
	}
	if docs != 2 {
		t.Errorf("expected 2 documents, got %d", docs)
	}
	if len(issues) != 1 {
		t.Fatalf("expected 1 issue, got %v", issues)
	}
	if !strings.Contains(issues[0], "broken") || !strings.Contains(issues[0], "spec.workloadType must be") {
		t.Errorf("unexpected issue: %q", issues[0])
	}
}

func TestLintCommand(t *testing.T) {
	validDoc := `apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-good
spec:
  branch: feature/a
  workloadType: Deployment
`
	invalidDoc := `apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-broken
spec:
  branch: feature/b
  workloadType: Pod
`

	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.yaml")
	badPath := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(goodPath, []byte(validDoc), 0o644); err != nil {
		t.Fatalf("write good: %v", err)
	}
	if err := os.WriteFile(badPath, []byte(invalidDoc), 0o644); err != nil {
		t.Fatalf("write bad: %v", err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewLintCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}

	t.Run("valid file returns no error", func(t *testing.T) {
		out, err := run(goodPath)
		if err != nil {
			t.Errorf("expected success, got error: %v", err)
		}
		if !strings.Contains(out, "Validation passed") {
			t.Errorf("expected success output, got: %s", out)
		}
	})

	t.Run("invalid file returns error", func(t *testing.T) {
		out, err := run(badPath)
		if err == nil {
			t.Fatal("expected lint error, got nil")
		}
		if !strings.Contains(err.Error(), "lint failed") {
			t.Errorf("expected 'lint failed' error, got: %v", err)
		}
		if !strings.Contains(out, "spec.workloadType must be") {
			t.Errorf("expected issue in output, got: %s", out)
		}
	})

	t.Run("directory lints all files and reports failure", func(t *testing.T) {
		_, err := run(dir)
		if err == nil {
			t.Fatal("expected directory lint to fail because of bad.yaml, got nil")
		}
	})
}

func TestResolveLintPathsDirectory(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "nested")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	writeEmpty := func(p string) {
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	writeEmpty(filepath.Join(dir, "a.yaml"))
	writeEmpty(filepath.Join(dir, "b.yml"))
	writeEmpty(filepath.Join(dir, "ignore.txt"))
	writeEmpty(filepath.Join(sub, "c.yaml"))

	// Non-recursive: only top-level yaml/yml files.
	paths, err := resolveLintPaths([]string{dir}, false)
	if err != nil {
		t.Fatalf("resolveLintPaths: %v", err)
	}
	if len(paths) != 2 {
		t.Errorf("non-recursive: expected 2 files, got %v", paths)
	}

	// Recursive: includes the nested file.
	paths, err = resolveLintPaths([]string{dir}, true)
	if err != nil {
		t.Fatalf("resolveLintPaths recursive: %v", err)
	}
	if len(paths) != 3 {
		t.Errorf("recursive: expected 3 files, got %v", paths)
	}
}

// TestLintMatchesAdmissionLimits checks that lint refuses what the admission
// webhook refuses: a TTL that is not positive, and a name too long for the
// workload's derived names.
func TestLintMatchesAdmissionLimits(t *testing.T) {
	for _, ttl := range []string{"-1h", "0s"} {
		if err := validateTTLFormat(ttl); err == nil {
			t.Errorf("validateTTLFormat(%q) accepted a TTL that is not positive", ttl)
		}
	}
	long := &experimentalv1.Experiment{}
	long.Name = prefixDynamic + strings.Repeat("a", experimentalv1.MaxNameLength)
	long.Spec.Branch = "feature/x"
	long.Spec.WorkloadType = experimentalv1.WorkloadTypeDeployment
	issues := validateRequiredFields(long, modeDynamic)
	if len(issues) != 1 || !strings.Contains(issues[0], "above the limit") {
		t.Errorf("issues for a long name = %v, want one length issue", issues)
	}
	if issues := validateRequiredFields(long, modeSynced); len(issues) != 0 {
		t.Errorf("issues for a long synced name = %v, want none: the chart names synced objects", issues)
	}
}
