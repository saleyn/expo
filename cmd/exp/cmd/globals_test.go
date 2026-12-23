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
)

const (
	globalsTestBranch   = "feature/x"
	globalsTestWorkload = "StatefulSet"
	globalsTestConfig   = "globals:\n  workloadType: " + globalsTestWorkload + "\n  replicas: 2\n" +
		"  config:\n    LOG_LEVEL: info\n  registry: r.io/app\n"
	globalsTestEntry = "experiments:\n  - name: checkout\n    branch: feature/checkout\n"
)

// writeGlobalsTree creates <root>/config/globals.yaml and <root>/apps/exp.yaml,
// and returns the root plus the experiment file path.
func writeGlobalsTree(t *testing.T, globals string) (string, string) {
	t.Helper()
	root := t.TempDir()
	if globals != "" {
		dir := filepath.Join(root, "config")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "globals.yaml"), []byte(globals), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	apps := filepath.Join(root, "apps")
	if err := os.MkdirAll(apps, 0o750); err != nil {
		t.Fatal(err)
	}
	exp := filepath.Join(apps, "exp.yaml")
	if err := os.WriteFile(exp, []byte(globalsTestEntry), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, exp
}

func TestFindGlobalsFileWalksUp(t *testing.T) {
	root, exp := writeGlobalsTree(t, globalsTestConfig)
	got, err := findGlobalsFile(exp)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "config", "globals.yaml"); got != want {
		t.Fatalf("findGlobalsFile = %q, want %q", got, want)
	}
}

func TestFindGlobalsFileNone(t *testing.T) {
	_, exp := writeGlobalsTree(t, "")
	got, err := findGlobalsFile(exp)
	if err != nil {
		t.Fatal(err)
	}
	// The temp root has no config/globals.yaml. Walking up may still find one
	// elsewhere on the machine, so only check that the result is not inside the
	// temp root.
	if strings.HasPrefix(got, filepath.Dir(filepath.Dir(exp))) {
		t.Fatalf("findGlobalsFile found %q inside a tree with no globals file", got)
	}
}

func TestResolveGlobalsFlagWins(t *testing.T) {
	root, exp := writeGlobalsTree(t, globalsTestConfig)
	other := filepath.Join(root, "other.yaml")
	if err := os.WriteFile(other, []byte("globals:\n  replicas: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	globals, err := resolveGlobals(other, exp)
	if err != nil {
		t.Fatal(err)
	}
	if globals[keyReplicas] != 5.0 {
		t.Fatalf("replicas = %v, want 5 from the flag file", globals[keyReplicas])
	}
	if _, ok := globals["workloadType"]; ok {
		t.Fatal("flag file should replace the discovered config, not merge with it")
	}
}

func TestResolveGlobalsMissingFlagFileFails(t *testing.T) {
	_, exp := writeGlobalsTree(t, "")
	if _, err := resolveGlobals(filepath.Join(t.TempDir(), "nope.yaml"), exp); err == nil {
		t.Fatal("expected an error for a missing --globals file")
	}
}

func TestLoadGlobalsFileRejectsBadShapes(t *testing.T) {
	cases := map[string]string{
		"unknown top-level": "globals:\n  replicas: 1\nexperiments: []\n",
		"name in globals":   "globals:\n  name: checkout\n",
		"branch in globals": "globals:\n  branch: feature/x\n",
		"globals not map":   "globals: 3\n",
	}
	for label, body := range cases {
		t.Run(label, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "globals.yaml")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadGlobalsFile(path); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParseApplyFilesWithPrecedence(t *testing.T) {
	config := map[string]any{
		"workloadType": globalsTestWorkload,
		keyReplicas:    2.0,
		"config":       map[string]any{"LOG_LEVEL": "info"},
	}
	data := []byte("globals:\n  replicas: 4\n  config:\n    LOG_LEVEL: debug\n" +
		"experiments:\n  - name: a\n    branch: feature/a\n  - name: b\n    branch: feature/b\n    replicas: 6\n")
	files, err := ParseApplyFilesWith(data, config)
	if err != nil {
		t.Fatal(err)
	}
	if files[0].WorkloadType != globalsTestWorkload {
		t.Errorf("config workloadType not applied: %q", files[0].WorkloadType)
	}
	if files[0].Replicas == nil || *files[0].Replicas != 4 {
		t.Errorf("file globals should override config replicas: %v", files[0].Replicas)
	}
	if files[1].Replicas == nil || *files[1].Replicas != 6 {
		t.Errorf("entry replicas should override globals: %v", files[1].Replicas)
	}
	if files[0].Config["LOG_LEVEL"] != "debug" {
		t.Errorf("file globals config not applied: %v", files[0].Config)
	}
}

func TestParseApplyFilesWithSingleEntryGlobals(t *testing.T) {
	data := []byte("globals:\n  traffic: none\nbranch: feature/solo\ntrafficPercent: 3\n")
	files, err := ParseApplyFilesWith(data, map[string]any{keyReplicas: 2.0})
	if err != nil {
		t.Fatal(err)
	}
	if files[0].Replicas == nil || *files[0].Replicas != 2 {
		t.Errorf("config replicas not applied to a single entry: %v", files[0].Replicas)
	}
	if files[0].Traffic != "none" {
		t.Errorf("file globals traffic not applied: %q", files[0].Traffic)
	}
}

func TestParseApplyFilesWithIgnoresChartOnlyKeys(t *testing.T) {
	config := map[string]any{"registry": "r.io/app", "defaultReplicas": 1.0, "containerPort": 8080.0}
	files, err := ParseApplyFilesWith([]byte("branch: feature/x\n"), config)
	if err != nil {
		t.Fatalf("chart-only globals keys should be ignored, got: %v", err)
	}
	if files[0].Branch != globalsTestBranch {
		t.Fatalf("branch = %q", files[0].Branch)
	}
}

func TestParseApplyFilesWithRejectsUnknownGlobalsKey(t *testing.T) {
	config := map[string]any{"replcias": 2.0}
	if _, err := ParseApplyFilesWith([]byte("branch: feature/x\n"), config); err == nil {
		t.Fatal("a misspelled globals key should be an error")
	}
}

func TestLintFileWithConfigGlobals(t *testing.T) {
	// ttl is ignored in synced mode, so lint warns about it there and not in
	// dynamic mode. The mode comes from the config globals.
	dir := t.TempDir()
	path := filepath.Join(dir, "values.yaml")
	body := "experiments:\n  - name: x\n    branch: feature/x\n    ttl: 7d\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	synced, _, err := lintFileWith(path, map[string]any{keyMode: modeSynced})
	if err != nil {
		t.Fatal(err)
	}
	if !hasIssueContaining(synced, "ttl") {
		t.Fatalf("expected a ttl warning under synced mode from config, got %v", synced)
	}
	dynamic, _, err := lintFileWith(path, map[string]any{keyMode: modeDynamic})
	if err != nil {
		t.Fatal(err)
	}
	if hasIssueContaining(dynamic, "ttl") {
		t.Fatalf("ttl should not be warned under dynamic mode, got %v", dynamic)
	}
}

func hasIssueContaining(issues []string, text string) bool {
	for _, issue := range issues {
		if strings.Contains(issue, text) {
			return true
		}
	}
	return false
}

func TestLintFileWithRejectsIdentityKeyInGlobals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "values.yaml")
	body := "globals:\n  name: x\nexperiments:\n  - branch: feature/x\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lintFileWith(path, nil); err == nil {
		t.Fatal("expected an error for name in globals")
	}
}
