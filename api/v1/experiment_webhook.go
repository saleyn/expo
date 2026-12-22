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

package v1

import (
	"regexp"

	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Validation functions for Experiment resources
// These functions can be called from the controller, CLI tools, and admission webhooks

// validClusterNames holds the list of known cluster names (can be populated from config)
var validClusterNames = make(map[string]bool)

// SetValidClusterNames sets the list of valid cluster names for validation
func SetValidClusterNames(clusters []string) {
	validClusterNames = make(map[string]bool)
	for _, cluster := range clusters {
		validClusterNames[cluster] = true
	}
}

// IsValidClusterName checks if a cluster name is in the valid list
func IsValidClusterName(cluster string) bool {
	if len(validClusterNames) == 0 {
		return true // Skip validation if no clusters are configured
	}
	return validClusterNames[cluster]
}

// GetValidClusterNames returns the list of valid cluster names
func GetValidClusterNames() []string {
	names := make([]string, 0, len(validClusterNames))
	for name := range validClusterNames {
		names = append(names, name)
	}
	return names
}

// ValidateBaselineSelector checks if a selector string is well-formed
func ValidateBaselineSelector(selector map[string]string) *field.Error {
	if len(selector) == 0 {
		return nil
	}

	// Basic validation: check that all keys and values are non-empty
	// and follow Kubernetes label naming conventions
	labelRegex := regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]{0,61}[a-zA-Z0-9])?$`)

	for key, value := range selector {
		if key == "" || value == "" {
			return field.Invalid(
				field.NewPath("spec").Child("baselineSelector"),
				selector,
				"all label keys and values must be non-empty",
			)
		}

		if !labelRegex.MatchString(key) || !labelRegex.MatchString(value) {
			return field.Invalid(
				field.NewPath("spec").Child("baselineSelector"),
				selector,
				"label keys and values must follow Kubernetes naming conventions",
			)
		}
	}

	return nil
}
