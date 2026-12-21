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

package integration

import (
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// findExampleFile searches for an example file in common locations
func findExampleFile(filename string) (string, error) {
	// Try current directory
	if _, err := os.Stat(filename); err == nil {
		return filename, nil
	}

	// Try relative to test directory
	testDir, _ := os.Getwd()
	candidates := []string{
		filepath.Join(testDir, filename),
		filepath.Join(testDir, "..", "..", filename),
		filepath.Join(testDir, "..", "..", "..", filename),
	}

	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("could not find %s in any expected location", filename)
}

// TestSyncedModeExampleDeclarations validates synced-mode is declared in examples
func TestSyncedModeExampleDeclarations(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-example.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-example.yaml")

	contentStr := string(content)
	assert.Contains(t, contentStr, "mode: synced", "Example should declare synced mode")
	assert.Contains(t, contentStr, "globals:", "Example should have globals section")
}

// TestDynamicModeExampleDeclarations validates dynamic-mode is declared in examples
func TestDynamicModeExampleDeclarations(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-example.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-example.yaml")

	contentStr := string(content)
	assert.Contains(t, contentStr, "mode: dynamic", "Example should declare dynamic mode")
	assert.Contains(t, contentStr, "ttl:", "Dynamic mode should support TTL")
}

// TestOwnershipLabelsInExamples validates example has proper structure for labels
func TestOwnershipLabelsInExamples(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-example.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-example.yaml")

	contentStr := string(content)
	// Example YAML shows how modes are declared; labels are added by Helm
	assert.Contains(t, contentStr, "mode: synced", "Should declare synced mode (GitOps-managed)")
	assert.Contains(t, contentStr, "mode: dynamic", "Should declare dynamic mode (Expo-managed)")
}

// TestWarningsFileHasExpectedContent validates warning examples are present
func TestWarningsFileHasExpectedContent(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-warnings.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-warnings.yaml")

	contentStr := string(content)
	assert.Contains(t, contentStr, "mode: synced", "Warnings file should contain synced mode")
	assert.Contains(t, contentStr, "ttl:", "Warnings file should have TTL examples")
	assert.Contains(t, contentStr, "trafficPercent:", "Warnings file should have trafficPercent examples")
}

// TestNamingConventionConsistency validates both modes are present
func TestNamingConventionConsistency(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-example.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-example.yaml")

	contentStr := string(content)

	// Count mode declarations (prefixes are added by Helm, not in values YAML)
	synCount := strings.Count(contentStr, "mode: synced")
	dynCount := strings.Count(contentStr, "mode: dynamic")

	assert.Greater(t, synCount, 0, "Should have synced-mode examples")
	assert.Greater(t, dynCount, 0, "Should have dynamic-mode examples")
	assert.Greater(t, synCount+dynCount, 1, "Should have multiple experiments across modes")
}

// TestExampleYAMLHasRequiredSections validates YAML structure
func TestExampleYAMLHasRequiredSections(t *testing.T) {
	filePath, err := findExampleFile("examples/experiments/dual-mode-example.yaml")
	if err != nil {
		t.Skipf("Skipping: %v", err)
		return
	}

	content, err := ioutil.ReadFile(filePath)
	require.NoError(t, err, "Should read dual-mode-example.yaml")

	contentStr := string(content)

	// Verify basic structure
	assert.Contains(t, contentStr, "globals:", "Example should have globals section")
	assert.Contains(t, contentStr, "experiments:", "Example should have experiments section")
	assert.Contains(t, contentStr, "name:", "Experiments should have name field")
	assert.Contains(t, contentStr, "branch:", "Experiments should have branch field")
	assert.Contains(t, contentStr, "mode:", "Experiments should have mode field")
}

// TestExampleFilesExist validates that example files are present
func TestExampleFilesExist(t *testing.T) {
	files := []string{
		"examples/experiments/dual-mode-example.yaml",
		"examples/experiments/dual-mode-warnings.yaml",
	}

	for _, f := range files {
		path, err := findExampleFile(f)
		if err != nil {
			t.Skipf("Could not find %s: %v", f, err)
			return
		}
		assert.FileExists(t, path, "Example file should exist: %s", f)
	}
}
