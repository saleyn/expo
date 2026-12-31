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

package webhook

import (
	"encoding/json"
	"strings"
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
			msgSubstr: testValidationPassed,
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
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      tt.expName,
					Namespace: testNamespace,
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
		baseline  map[string]string
		allowed   bool
		msgSubstr string
	}{
		{
			name:      "valid traffic mode - none",
			traffic:   experimentalv1.TrafficModeNone,
			allowed:   true,
			msgSubstr: testValidationPassed,
		},
		{
			name:      "valid traffic mode - split with host",
			traffic:   experimentalv1.TrafficModeSplit,
			host:      new("api.example.com"),
			allowed:   true,
			msgSubstr: testValidationPassed,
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
		}, {
			name:      "all mode is refused",
			traffic:   "all",
			baseline:  map[string]string{"app": "checkout"},
			allowed:   false,
			msgSubstr: "must be 'none' or 'split'",
		},
	}

	av := NewAdmissionValidator([]string{})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testExperimentName,
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:           testBranch,
					WorkloadType:     experimentalv1.WorkloadTypeDeployment,
					Traffic:          tt.traffic,
					Host:             tt.host,
					BaselineSelector: tt.baseline,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      testExperimentName,
					Namespace: testNamespace,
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
		name          string
		clusters      []string
		validClusters []string
		allowed       bool
		msgSubstr     string
	}{
		{
			name:          "valid cluster targeting",
			clusters:      []string{testStagingEU},
			validClusters: []string{testStagingEU, "staging-us", "production"},
			allowed:       true,
			msgSubstr:     testValidationPassed,
		},
		{
			name:          "invalid cluster name",
			clusters:      []string{"us-west-99"},
			validClusters: []string{testStagingEU, "staging-us"},
			allowed:       false,
			msgSubstr:     "Invalid cluster name",
		},
		{
			name:          "no cluster targeting (empty list)",
			clusters:      []string{},
			validClusters: []string{testStagingEU},
			allowed:       true,
			msgSubstr:     testValidationPassed,
		},
		{
			name:          "no validation if clusters not configured",
			clusters:      []string{"any-cluster"},
			validClusters: []string{},
			allowed:       true,
			msgSubstr:     testValidationPassed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			av := NewAdmissionValidator(tt.validClusters)

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testExperimentName,
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         testBranch,
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					Traffic:        experimentalv1.TrafficModeNone,
					TargetClusters: tt.clusters,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      testExperimentName,
					Namespace: testNamespace,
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
		name         string
		workloadType experimentalv1.WorkloadType
		allowed      bool
		msgSubstr    string
	}{
		{
			name:         "valid workload type - Deployment",
			workloadType: experimentalv1.WorkloadTypeDeployment,
			allowed:      true,
			msgSubstr:    testValidationPassed,
		},
		{
			name:         "valid workload type - StatefulSet",
			workloadType: experimentalv1.WorkloadTypeStatefulSet,
			allowed:      true,
			msgSubstr:    testValidationPassed,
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
					Name:      testExperimentName,
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: tt.workloadType,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			expJSON, _ := json.Marshal(exp)
			ar := &admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Name:      testExperimentName,
					Namespace: testNamespace,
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

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestAdmissionValidator_RejectsBackendSpecificFields(t *testing.T) {
	saved := experimentalv1.BackendSpecificFields
	t.Cleanup(func() {
		experimentalv1.BackendSpecificFields = saved
		experimentalv1.SetTrafficBackend("")
	})
	experimentalv1.BackendSpecificFields = []experimentalv1.BackendSpecificField{{
		Path:     "spec.match.cookie",
		Backends: []string{experimentalv1.TrafficBackendGateway},
		IsSet: func(spec *experimentalv1.ExperimentSpec) bool {
			return spec.Match != nil && spec.Match.Cookie != nil
		},
	}}

	cookie := "canary"
	host := "api.example.com"
	exp := &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: testExperimentName, Namespace: testNamespace},
		Spec: experimentalv1.ExperimentSpec{
			Branch:       testBranch,
			WorkloadType: experimentalv1.WorkloadTypeDeployment,
			Traffic:      experimentalv1.TrafficModeSplit,
			Host:         &host,
			Match:        &experimentalv1.TrafficMatch{Cookie: &cookie},
		},
	}
	expJSON, _ := json.Marshal(exp)
	ar := &admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{
		Operation: admissionv1.Create, Name: testExperimentName, Namespace: testNamespace,
		Object: runtime.RawExtension{Raw: expJSON},
	}}

	for _, tc := range []struct {
		backend string
		allowed bool
	}{
		{"", false}, // unset is the default backend, nginx
		{experimentalv1.TrafficBackendNginx, false},
		{experimentalv1.TrafficBackendGateway, true},
	} {
		experimentalv1.SetTrafficBackend(tc.backend)
		resp := NewAdmissionValidator(nil).ValidateExperiment(ar)
		if resp.Allowed != tc.allowed {
			t.Fatalf("backend %q: allowed=%v, want %v (%s)", tc.backend, resp.Allowed, tc.allowed, resp.Result.Message)
		}
		if !tc.allowed && !strings.Contains(resp.Result.Message, "not supported by the nginx traffic backend") {
			t.Fatalf("backend %q: message must name the field and backend, got %q", tc.backend, resp.Result.Message)
		}
	}
}

// TestAdmissionValidator_SelectByHeader checks the backend and the reserved name.
func TestAdmissionValidator_SelectByHeader(t *testing.T) {
	t.Cleanup(func() { experimentalv1.SetTrafficBackend("") })
	for _, tc := range []struct{ name, backend, want string }{
		{testExperimentName, experimentalv1.TrafficBackendGateway, ""},
		{testExperimentName, experimentalv1.TrafficBackendNginx, "spec.selectByHeader is not supported by the nginx"},
		{"experiment-dyn-production", experimentalv1.TrafficBackendGateway, "chooses production"},
	} {
		experimentalv1.SetTrafficBackend(tc.backend)
		expJSON, _ := json.Marshal(&experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch: testBranch, WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic: experimentalv1.TrafficModeSplit, Host: new("api.example.com"), SelectByHeader: true,
			},
		})
		resp := NewAdmissionValidator(nil).ValidateExperiment(&admissionv1.AdmissionReview{
			Request: &admissionv1.AdmissionRequest{Operation: admissionv1.Create, Name: tc.name,
				Namespace: testNamespace, Object: runtime.RawExtension{Raw: expJSON}},
		})
		if resp.Allowed != (tc.want == "") {
			t.Errorf("%s on %s: allowed = %v", tc.name, tc.backend, resp.Allowed)
		} else if tc.want != "" && !strings.Contains(resp.Result.Message, tc.want) {
			t.Errorf("%s on %s: message = %q, want %q", tc.name, tc.backend, resp.Result.Message, tc.want)
		}
	}
}

// TestAdmissionValidator_ExternalRouter checks that an external router allows
// no field that chooses requests, on either backend.
func TestAdmissionValidator_ExternalRouter(t *testing.T) {
	t.Cleanup(func() { experimentalv1.SetTrafficBackend("") })
	spec := func(change func(*experimentalv1.ExperimentSpec)) *experimentalv1.ExperimentSpec {
		s := &experimentalv1.ExperimentSpec{
			Branch: testBranch, WorkloadType: experimentalv1.WorkloadTypeDeployment,
			Traffic: experimentalv1.TrafficModeSplit, Host: new("api.example.com"),
			Router: experimentalv1.RouterExternal,
		}
		change(s)
		return s
	}
	for _, tc := range []struct {
		name, want string
		change     func(*experimentalv1.ExperimentSpec)
	}{
		{"no rule", "", func(*experimentalv1.ExperimentSpec) {}},
		{"splitBy: request", "", func(s *experimentalv1.ExperimentSpec) { s.SplitBy = experimentalv1.SplitByRequest }},
		{"no split", "", func(s *experimentalv1.ExperimentSpec) { s.Traffic = experimentalv1.TrafficModeNone }},
		{"no host", "host field is required", func(s *experimentalv1.ExperimentSpec) { s.Host = nil }},
		{"match", "spec.match cannot be set with router: external",
			func(s *experimentalv1.ExperimentSpec) { s.Match = &experimentalv1.TrafficMatch{} }},
		{"splitBy: user", "spec.splitBy: user cannot be set with router: external",
			func(s *experimentalv1.ExperimentSpec) { s.SplitBy = experimentalv1.SplitByUser }},
		{"selectByHeader", "spec.selectByHeader cannot be set with router: external",
			func(s *experimentalv1.ExperimentSpec) { s.SelectByHeader = true }},
		{"experimentGroup", "spec.experimentGroup cannot be set with router: external",
			func(s *experimentalv1.ExperimentSpec) { s.ExperimentGroup = new("shop") }},
	} {
		for _, backend := range []string{experimentalv1.TrafficBackendNginx, experimentalv1.TrafficBackendGateway} {
			experimentalv1.SetTrafficBackend(backend)
			expJSON, _ := json.Marshal(&experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{Name: testExperimentName, Namespace: testNamespace},
				Spec:       *spec(tc.change),
			})
			resp := NewAdmissionValidator(nil).ValidateExperiment(&admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{Operation: admissionv1.Create, Name: testExperimentName,
					Namespace: testNamespace, Object: runtime.RawExtension{Raw: expJSON}},
			})
			if resp.Allowed != (tc.want == "") {
				t.Errorf("%s on %s: allowed = %v", tc.name, backend, resp.Allowed)
			} else if tc.want != "" && !strings.Contains(resp.Result.Message, tc.want) {
				t.Errorf("%s on %s: message = %q, want %q", tc.name, backend, resp.Result.Message, tc.want)
			}
		}
	}
}
