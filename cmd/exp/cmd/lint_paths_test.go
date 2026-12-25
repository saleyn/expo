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
)

// runLintArgs runs expo lint with args and returns its output and error.
func runLintArgs(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewLintCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func writeFileIn(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const lintGoodDoc = "branch: feature/checkout-v2\nnamespace: production\ntraffic: none\n"

func TestLintDirectoryRecursion(t *testing.T) {
	dir := t.TempDir()
	writeFileIn(t, dir, "top.yaml", lintGoodDoc)
	writeFileIn(t, dir, "nested/deep.yml", lintGoodDoc)
	writeFileIn(t, dir, "notes.txt", "not yaml")

	out, err := runLintArgs(t, dir)
	if err != nil {
		t.Fatalf("lint without -R: %v", err)
	}
	if strings.Contains(out, "deep.yml") {
		t.Errorf("non-recursive lint descended into a subdirectory:\n%s", out)
	}

	out, err = runLintArgs(t, "-R", dir)
	if err != nil {
		t.Fatalf("lint -R: %v", err)
	}
	if !strings.Contains(out, "deep.yml") {
		t.Errorf("recursive lint skipped the subdirectory:\n%s", out)
	}
}

func TestLintNoYAMLFilesIsAnError(t *testing.T) {
	dir := t.TempDir()
	writeFileIn(t, dir, "notes.txt", "x")
	if _, err := runLintArgs(t, dir); err == nil || !strings.Contains(err.Error(), "no YAML files") {
		t.Fatalf("lint of a directory without YAML = %v, want no-files error", err)
	}
}

func TestLintMissingPathIsAnError(t *testing.T) {
	if _, err := runLintArgs(t, filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Fatal("lint of a missing path returned no error")
	}
}

func TestLintReportsInvalidExperiment(t *testing.T) {
	dir := t.TempDir()
	bad := writeFileIn(t, dir, "bad.yaml", "branch: feature/x\ntraffic: teleport\n")
	out, err := runLintArgs(t, bad)
	if err == nil || !strings.Contains(err.Error(), "lint failed") {
		t.Fatalf("lint of an invalid experiment = %v, want lint failed", err)
	}
	if !strings.Contains(out, "✗") {
		t.Errorf("output does not mark the file as failing:\n%s", out)
	}
}

func TestLintPassesValidExperiment(t *testing.T) {
	dir := t.TempDir()
	good := writeFileIn(t, dir, "good.yaml", lintGoodDoc)
	out, err := runLintArgs(t, good)
	if err != nil {
		t.Fatalf("lint of a valid experiment: %v", err)
	}
	if !strings.Contains(out, "Validation passed") {
		t.Errorf("output does not report success:\n%s", out)
	}
}

func TestLintRejectsUnknownGitProvider(t *testing.T) {
	dir := t.TempDir()
	path := writeFileIn(t, dir, "git.yaml", lintGoodDoc+"gitProvider: bitbucket\n")
	if _, err := runLintArgs(t, path); err == nil {
		t.Fatal("lint accepted an unknown gitProvider")
	}
}

func TestCollectYAMLFilesMissingDirectory(t *testing.T) {
	if _, err := collectYAMLFiles(filepath.Join(t.TempDir(), "absent"), true); err == nil {
		t.Fatal("collectYAMLFiles() of a missing directory returned no error")
	}
}

func TestLintFileMissingPath(t *testing.T) {
	if _, _, err := lintFile(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Fatal("lintFile() of a missing file returned no error")
	}
}

func TestIsValidLabelKey(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"", false},
		{strings.Repeat("a", 64), false},
		{labelApp, true},
		{"app.kubernetes.io-name", true},
		{"bad key", false},
		{"Upper", false},
	}
	for _, tt := range tests {
		if got := isValidLabelKey(tt.key); got != tt.want {
			t.Errorf("isValidLabelKey(%q) = %v, want %v", tt.key, got, tt.want)
		}
	}
}
