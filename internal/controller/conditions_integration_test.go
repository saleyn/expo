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

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestReadyConditionAggregation tests Ready condition as aggregate of prerequisites
func TestReadyConditionAggregation(t *testing.T) {
	tests := []struct {
		name       string
		conditions map[string]metav1.ConditionStatus
		wantReady  bool
	}{
		{
			name: "all prerequisites met",
			conditions: map[string]metav1.ConditionStatus{
				experimentalv1.ConditionSpecValid:        metav1.ConditionTrue,
				experimentalv1.ConditionResourcesCreated: metav1.ConditionTrue,
				experimentalv1.ConditionTrafficRouted:    metav1.ConditionTrue,
			},
			wantReady: true,
		},
		{
			name: "ResourcesCreated false",
			conditions: map[string]metav1.ConditionStatus{
				experimentalv1.ConditionSpecValid:        metav1.ConditionTrue,
				experimentalv1.ConditionResourcesCreated: metav1.ConditionFalse,
				experimentalv1.ConditionTrafficRouted:    metav1.ConditionTrue,
			},
			wantReady: false,
		},
		{
			name: "TrafficRouted false",
			conditions: map[string]metav1.ConditionStatus{
				experimentalv1.ConditionSpecValid:        metav1.ConditionTrue,
				experimentalv1.ConditionResourcesCreated: metav1.ConditionTrue,
				experimentalv1.ConditionTrafficRouted:    metav1.ConditionFalse,
			},
			wantReady: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Status:     experimentalv1.ExperimentStatus{},
			}

			// Set conditions based on test case
			for condType, status := range tt.conditions {
				setCondition(&exp.Status, condType, status, "Test", "Test condition")
			}

			// Mock reconciler to test isExperimentReady
			reconciler := &ExperimentReconciler{}
			isReady := reconciler.isExperimentReady(exp)

			if isReady != tt.wantReady {
				t.Errorf("Expected Ready=%v, got %v", tt.wantReady, isReady)
			}
		})
	}
}

// TestConditionTypes verifies all condition types are defined
func TestConditionTypes(t *testing.T) {
	conditions := []string{
		experimentalv1.ConditionControllerActive,
		experimentalv1.ConditionSpecValid,
		experimentalv1.ConditionResourcesCreated,
		experimentalv1.ConditionTrafficRouted,
		experimentalv1.ConditionReady,
	}

	expectedCount := 5
	if len(conditions) != expectedCount {
		t.Errorf("Expected %d condition types, got %d", expectedCount, len(conditions))
	}

	// Verify no duplicates
	seen := make(map[string]bool)
	for _, cond := range conditions {
		if seen[cond] {
			t.Errorf("Duplicate condition type: %s", cond)
		}
		seen[cond] = true
	}

	expectedConditions := map[string]bool{
		"ControllerActive":    false,
		"SpecValid":           false,
		"ResourcesCreated":    false,
		"TrafficRouted":       false,
		"Ready":               false,
	}

	for cond := range seen {
		if _, exists := expectedConditions[cond]; !exists {
			t.Errorf("Unexpected condition type: %s", cond)
		}
	}
}
