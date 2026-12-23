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

package utils

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGetNonEmptyLines(t *testing.T) {
	got := GetNonEmptyLines("first\n\nsecond\nthird\n")
	want := []string{"first", "second", "third"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GetNonEmptyLines() = %q, want %q", got, want)
	}
	if got := GetNonEmptyLines(""); len(got) != 0 {
		t.Errorf("GetNonEmptyLines(\"\") = %q, want no lines", got)
	}
}

func TestGetProjectDirReturnsWorkingDirectory(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := GetProjectDir()
	if err != nil {
		t.Fatalf("GetProjectDir() error: %v", err)
	}
	// The tests run in test/utils, which does not contain /test/e2e, so the
	// directory is returned unchanged.
	if got != wd {
		t.Errorf("GetProjectDir() = %q, want %q", got, wd)
	}
}

func TestUncommentCode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "keep: true\n# first: 1\n# second: 2\ntail: end\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	target := "# first: 1\n# second: 2"
	if err := UncommentCode(path, target, "# "); err != nil {
		t.Fatalf("UncommentCode() error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "keep: true\nfirst: 1\nsecond: 2\ntail: end\n"
	if string(data) != want {
		t.Errorf("file after UncommentCode = %q, want %q", data, want)
	}
}

func TestUncommentCodeErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "missing-target.yaml")
	if err := os.WriteFile(path, []byte("plain: text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := UncommentCode(path, "# absent", "# ")
	if err == nil || !strings.Contains(err.Error(), "unable to find the code") {
		t.Errorf("expected a missing-target error, got %v", err)
	}

	err = UncommentCode(filepath.Join(dir, "does-not-exist.yaml"), "# x", "# ")
	if err == nil || !strings.Contains(err.Error(), "failed to read file") {
		t.Errorf("expected a read error for a missing file, got %v", err)
	}
}
