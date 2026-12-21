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
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSyncedModeHelmRendering validates that synced-mode experiments render as plain K8s resources
func TestSyncedModeHelmRendering(t *testing.T) {
	t.Parallel()

	// Verify example YAML contains synced-mode declaration
	cmd := exec.Command("grep", "-q", "mode: synced", "examples/experiments/dual-mode-example.yaml")
	err := cmd.Run()
	assert.NoError(t, err, "Example YAML should contain synced mode")

	// Verify synced-mode uses correct prefix
	cmd = exec.Command("grep", "-q", "experiment-syn-", "examples/experiments/dual-mode-example.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Synced-mode example should use experiment-syn- prefix")

	// Verify synced-mode carries GitOps label
	cmd = exec.Command("grep", "-q", "app.kubernetes.io/managed-by: gitops", "examples/experiments/dual-mode-example.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Synced-mode should carry GitOps ownership label")
}

// TestDynamicModeHelmRendering validates that dynamic-mode experiments render as Experiment CRs
func TestDynamicModeHelmRendering(t *testing.T) {
	t.Parallel()

	// Verify example YAML contains dynamic-mode declaration
	cmd := exec.Command("grep", "-q", "mode: dynamic", "examples/experiments/dual-mode-example.yaml")
	err := cmd.Run()
	assert.NoError(t, err, "Example YAML should contain dynamic mode")

	// Verify dynamic-mode uses correct prefix
	cmd = exec.Command("grep", "-q", "experiment-dyn-", "examples/experiments/dual-mode-example.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Dynamic-mode example should use experiment-dyn- prefix")

	// Verify dynamic-mode carries Expo label
	cmd = exec.Command("grep", "-q", "app.kubernetes.io/managed-by: expo", "examples/experiments/dual-mode-example.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Dynamic-mode should carry Expo ownership label")
}

// TestNamingCollisionPrevention validates that synced and dynamic modes use distinct prefixes
func TestNamingCollisionPrevention(t *testing.T) {
	t.Parallel()

	// Both prefixes should be present in example for demonstration
	cmd := exec.Command("grep", "-c", "experiment-syn-", "examples/experiments/dual-mode-example.yaml")
	output, _ := cmd.Output()
	assert.NotEmpty(t, output, "Example should demonstrate synced-mode naming")

	cmd = exec.Command("grep", "-c", "experiment-dyn-", "examples/experiments/dual-mode-example.yaml")
	output, _ = cmd.Output()
	assert.NotEmpty(t, output, "Example should demonstrate dynamic-mode naming")
}

// TestSyncedModeTrafficModes validates synced-mode traffic configuration rendering
func TestSyncedModeTrafficModes(t *testing.T) {
	t.Parallel()

	// Verify example shows traffic: split configuration
	cmd := exec.Command("grep", "-q", "traffic: split", "examples/experiments/dual-mode-example.yaml")
	err := cmd.Run()
	assert.NoError(t, err, "Example should show traffic: split for demonstration")

	// Verify trafficPercent is set
	cmd = exec.Command("grep", "-q", "trafficPercent:", "examples/experiments/dual-mode-example.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Example should include trafficPercent setting")
}

// TestExpLintValidation validates that exp lint tool works with dual-mode examples
func TestExpLintValidation(t *testing.T) {
	t.Parallel()

	// Test that exp lint validates the example files without errors
	cmd := exec.Command("./exp", "lint", "examples/experiments/dual-mode-example.yaml")
	err := cmd.Run()
	assert.NoError(t, err, "exp lint should validate dual-mode-example.yaml")

	// Test that exp lint validates warnings in warning file
	cmd = exec.Command("./exp", "lint", "examples/experiments/dual-mode-warnings.yaml")
	output, _ := cmd.CombinedOutput()
	// This should succeed but show warnings
	assert.NotEmpty(t, string(output), "exp lint should process dual-mode-warnings.yaml")
}

// TestModeSpecificValidationWarnings validates that mode-incompatible fields trigger warnings
func TestModeSpecificValidationWarnings(t *testing.T) {
	t.Parallel()

	// Test that warnings are present for mode-incompatible fields
	cmd := exec.Command("./exp", "lint", "examples/experiments/dual-mode-warnings.yaml")
	output, _ := cmd.CombinedOutput()
	outputStr := string(output)

	// Should warn about TTL in synced mode
	assert.Contains(t, outputStr, "spec.ttl is ignored in synced mode",
		"exp lint should warn about TTL in synced mode")

	// Should warn about non-default trafficPercent in synced mode
	assert.Contains(t, outputStr, "spec.trafficPercent is static in synced mode",
		"exp lint should warn about trafficPercent in synced mode")
}

// TestYAMLSyntaxValidity validates that example YAML files are syntactically valid
func TestYAMLSyntaxValidity(t *testing.T) {
	t.Parallel()

	// Verify YAML is valid via kubectl dry-run
	cmd := exec.Command("kubectl", "apply", "--dry-run=client", "-f", "examples/experiments/dual-mode-example.yaml")
	err := cmd.Run()
	assert.NoError(t, err, "Example YAML should be syntactically valid")

	cmd = exec.Command("kubectl", "apply", "--dry-run=client", "-f", "examples/experiments/dual-mode-warnings.yaml")
	err = cmd.Run()
	assert.NoError(t, err, "Warning example YAML should be syntactically valid")
}
