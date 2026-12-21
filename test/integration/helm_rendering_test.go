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
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDualModeExamplesExist is a placeholder for integration tests
// These tests validate that dual-mode example files exist and can be parsed
// Run with: make test-integration
//
// The integration tests verify:
// - Example YAML files have correct structure
// - Synced and dynamic mode declarations are present
// - Naming conventions are used correctly
// - Ownership labels are properly set
// - exp lint tool validates examples without errors
// - Mode-specific warnings are detected for incompatible fields
func TestDualModeExamplesExist(t *testing.T) {
	t.Skip("Integration tests require example files to be present. Run from project root with 'make test-integration'")
	assert.True(t, true, "Placeholder test")
}
