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

package webhook

import (
	"encoding/json"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestAdmissionValidator_ValidateNamingConvention(t *testing.T) {
	tests := []struct {
		name      string
		expName   string
		allowed   bool
		msgSubstr string
	}{
		{
			name:      "valid naming convention",
			expName:   "experiment-dyn-checkout-v2",
			allowed:   true,
			msgSubstr: "Validation passed",
		},
		{
			name:      "invalid naming - no prefix",
			expName:   "checkout-v2",
			allowed:   false,
			msgSubstr: "must follow convention: experiment-dyn-*",
		},
		{
			name:      "invalid naming - wrong prefix",
			expName:   "experiment-syn-checkout-v2",
			allowed:   false,
			msgSubstr: "must follow convention: experiment-dyn-*",
		},
	}

	av := NewAdmissionValidator([]string{})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      tt.expName,
					Namespace: "default",
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      tt.expName,
					Namespace: "default",
					Object: runtime.RawExtension{
						Raw: expJSON,
					},
				},
			}

			response := av.ValidateExperiment(ar)

			if response.Allowed != tt.allowed {
				t.Errorf("Expected allowed=%v, got %v", tt.allowed, response.Allowed)
			}

			if tt.msgSubstr != "" && response.Result != nil {
				if !contains(response.Result.Message, tt.msgSubstr) {
					t.Errorf("Expected message to contain '%s', got '%s'", tt.msgSubstr, response.Result.Message)
				}
			}
		})
	}
}

func TestAdmissionValidator_ValidateTrafficMode(t *testing.T) {
	tests := []struct {
		name      string
		traffic   experimentalv1.TrafficMode
		host      *string
		allowed   bool
		msgSubstr string
	}{
		{
			name:      "valid traffic mode - none",
			traffic:   experimentalv1.TrafficModeNone,
			allowed:   true,
			msgSubstr: "Validation passed",
		},
		{
			name:      "valid traffic mode - split with host",
			traffic:   experimentalv1.TrafficModeSplit,
			host:      strPtr("api.example.com"),
			allowed:   true,
			msgSubstr: "Validation passed",
		},
		{
			name:      "invalid traffic mode",
			traffic:   "invalid",
			allowed:   false,
			msgSubstr: "Invalid traffic mode",
		},
		{
			name:      "split mode without host",
			traffic:   experimentalv1.TrafficModeSplit,
			host:      nil,
			allowed:   false,
			msgSubstr: "host field is required",
		},
	}

	av := NewAdmissionValidator([]string{})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "experiment-dyn-test",
					Namespace: "default",
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      tt.traffic,
					Host:         tt.host,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      "experiment-dyn-test",
					Namespace: "default",
					Object: runtime.RawExtension{
						Raw: expJSON,
					},
				},
			}

			response := av.ValidateExperiment(ar)

			if response.Allowed != tt.allowed {
				t.Errorf("Expected allowed=%v, got %v", tt.allowed, response.Allowed)
			}

			if tt.msgSubstr != "" && response.Result != nil {
				if !contains(response.Result.Message, tt.msgSubstr) {
					t.Errorf("Expected message to contain '%s', got '%s'", tt.msgSubstr, response.Result.Message)
				}
			}
		})
	}
}

func TestAdmissionValidator_ValidateClusterTargeting(t *testing.T) {
	tests := []struct {
		name           string
		clusters       []string
		validClusters  []string
		allowed        bool
		msgSubstr      string
	}{
		{
			name:          "valid cluster targeting",
			clusters:      []string{"staging-eu"},
			validClusters: []string{"staging-eu", "staging-us", "production"},
			allowed:       true,
			msgSubstr:     "Validation passed",
		},
		{
			name:          "invalid cluster name",
			clusters:      []string{"us-west-99"},
			validClusters: []string{"staging-eu", "staging-us"},
			allowed:       false,
			msgSubstr:     "Invalid cluster name",
		},
		{
			name:          "no cluster targeting (empty list)",
			clusters:      []string{},
			validClusters: []string{"staging-eu"},
			allowed:       true,
			msgSubstr:     "Validation passed",
		},
		{
			name:          "no validation if clusters not configured",
			clusters:      []string{"any-cluster"},
			validClusters: []string{},
			allowed:       true,
			msgSubstr:     "Validation passed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			av := NewAdmissionValidator(tt.validClusters)

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "experiment-dyn-test",
					Namespace: "default",
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         "feature/test",
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					Traffic:        experimentalv1.TrafficModeNone,
					TargetClusters: tt.clusters,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      "experiment-dyn-test",
					Namespace: "default",
					Object: runtime.RawExtension{
						Raw: expJSON,
					},
				},
			}

			response := av.ValidateExperiment(ar)

			if response.Allowed != tt.allowed {
				t.Errorf("Expected allowed=%v, got %v", tt.allowed, response.Allowed)
			}

			if tt.msgSubstr != "" && response.Result != nil {
				if !contains(response.Result.Message, tt.msgSubstr) {
					t.Errorf("Expected message to contain '%s', got '%s'", tt.msgSubstr, response.Result.Message)
				}
			}
		})
	}
}

func TestAdmissionValidator_ValidateWorkloadType(t *testing.T) {
	tests := []struct {
		name        string
		workloadType experimentalv1.WorkloadType
		allowed     bool
		msgSubstr   string
	}{
		{
			name:         "valid workload type - Deployment",
			workloadType: experimentalv1.WorkloadTypeDeployment,
			allowed:      true,
			msgSubstr:    "Validation passed",
		},
		{
			name:         "valid workload type - StatefulSet",
			workloadType: experimentalv1.WorkloadTypeStatefulSet,
			allowed:      true,
			msgSubstr:    "Validation passed",
		},
		{
			name:         "invalid workload type",
			workloadType: "InvalidType",
			allowed:      false,
			msgSubstr:    "Invalid workloadType",
		},
	}

	av := NewAdmissionValidator([]string{})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "experiment-dyn-test",
					Namespace: "default",
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: tt.workloadType,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      "experiment-dyn-test",
					Namespace: "default",
					Object: runtime.RawExtension{
						Raw: expJSON,
					},
				},
			}

			response := av.ValidateExperiment(ar)

			if response.Allowed != tt.allowed {
				t.Errorf("Expected allowed=%v, got %v", tt.allowed, response.Allowed)
			}

			if tt.msgSubstr != "" && response.Result != nil {
				if !contains(response.Result.Message, tt.msgSubstr) {
					t.Errorf("Expected message to contain '%s', got '%s'", tt.msgSubstr, response.Result.Message)
				}
			}
		})
	}
}

// Helper functions

func strPtr(s string) *string {
	return &s
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
