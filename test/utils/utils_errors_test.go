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

package utils

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunReturnsOutputOfSuccessfulCommand(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Run(exec.Command("sh", "-c", "echo hello"))
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if strings.TrimSpace(out) != "hello" {
		t.Errorf("Run() output = %q, want hello", out)
	}
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}
}

func TestRunReportsFailingCommand(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Run(exec.Command("sh", "-c", "echo boom; exit 3"))
	if err == nil {
		t.Fatal("Run() returned no error for a failing command")
	}
	if !strings.Contains(out, "boom") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Run() output %q and error %q should both carry the command output", out, err)
	}
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}
}

func TestUncommentCodeFailures(t *testing.T) {
	dir := t.TempDir()

	if err := UncommentCode(filepath.Join(dir, "missing.yaml"), "x", "# "); err == nil {
		t.Error("UncommentCode() on a missing file returned no error")
	}

	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("keep: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UncommentCode(path, "# not here: 1", "# "); err == nil {
		t.Error("UncommentCode() with a target that is absent returned no error")
	}
}

func TestUncommentCodeEmptyTargetLeavesFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "keep: true\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UncommentCode(path, "", "# "); err != nil {
		t.Fatalf("UncommentCode() with an empty target: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Errorf("file = %q, want unchanged %q", got, content)
	}
}
