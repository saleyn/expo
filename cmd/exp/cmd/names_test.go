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
	"slices"
	"strings"
	"testing"
)

func TestCreateNamesExperimentsKubernetesAccepts(t *testing.T) {
	for branch, want := range map[string]string{
		"feature/JIRA-123": "experiment-dyn-jira-123",
		"fix_thing":        "experiment-dyn-fix-thing",
		"feat/#12":         "experiment-dyn-feat-12",
	} {
		if got := branchToExperimentName(branch); got != want {
			t.Errorf("branchToExperimentName(%q) = %q, want %q", branch, got, want)
		}
	}
	cmd := NewCreateCmd()
	cmd.SetArgs([]string{"feature/###", "--dry-run"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "no letter or digit") {
		t.Errorf("a branch that gives no name: %v", err)
	}
}

func TestLintReportsInvalidNamesInBothModes(t *testing.T) {
	for _, mode := range []string{modeDynamic, modeSynced} {
		for name, valid := range map[string]bool{applyShortName: true, "JIRA-9": false, "fix_thing": false, "v1.2": false} {
			issues := errorIssues(lintEntry(map[string]any{
				keyName: name, keyBranch: "main", "mode": mode, "image": "app:1"}, 1))
			reported := slices.ContainsFunc(issues, func(s string) bool { return strings.Contains(s, "lowercase letters") })
			if reported == valid {
				t.Errorf("%s %q: issues = %v, want valid %v", mode, name, issues, valid)
			}
		}
	}
}

func TestLintBaselineSelectorKeys(t *testing.T) {
	for key, want := range map[string]string{
		"app.kubernetes.io/name": "",
		"Tier":                   warningPrefix,
		"Bad.Prefix/name":        "spec.baselineSelector",
		"-app":                   "spec.baselineSelector",
	} {
		exp := validExperiment()
		exp.Spec.BaselineSelector = map[string]string{key: "web"}
		issues := validateExperiment(exp)
		if want == "" && len(issues) > 0 || want != "" && (len(issues) == 0 || !strings.HasPrefix(issues[0], want)) {
			t.Errorf("%s: issues = %v, want prefix %q", key, issues, want)
		}
	}
}
