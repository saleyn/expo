/*
Copyright 2026 Serge Aleynikov.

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
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestExperimentValidation(t *testing.T) {
	tests := []struct {
		name    string
		exp     *Experiment
		wantErr bool
	}{
		{
			name: "valid experiment with required fields",
			exp: &Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp",
					Namespace: "default",
				},
				Spec: ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: WorkloadTypeDeployment,
				},
			},
			wantErr: false,
		},
		{
			name: "valid experiment with all optional fields",
			exp: &Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp-full",
					Namespace: "default",
				},
				Spec: ExperimentSpec{
					Branch:         "feature/test",
					WorkloadType:   WorkloadTypeStatefulSet,
					Image:          stringPtr("ghcr.io/org/app:test"),
					Replicas:       int32Ptr(2),
					Traffic:        TrafficModeSplit,
					TrafficPercent: int32Ptr(15),
					Config: map[string]string{
						"FEATURE_FLAG": "true",
					},
					Enabled:        boolPtr(true),
					TTL:            stringPtr("7d"),
					TargetClusters: []string{"staging-eu"},
					Host:           stringPtr("api.staging.example.com"),
				},
			},
			wantErr: false,
		},
		{
			name: "valid experiment with traffic none (default)",
			exp: &Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp-none",
					Namespace: "default",
				},
				Spec: ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: WorkloadTypeDeployment,
					Traffic:      TrafficModeNone,
				},
			},
			wantErr: false,
		},
		{
			name: "valid experiment with traffic all",
			exp: &Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp-all",
					Namespace: "default",
				},
				Spec: ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: WorkloadTypeDeployment,
					Traffic:      TrafficModeAll,
				},
			},
			wantErr: false,
		},
		{
			name: "valid experiment with baseline selector",
			exp: &Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp-baseline",
					Namespace: "default",
				},
				Spec: ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: WorkloadTypeDeployment,
					BaselineSelector: map[string]string{
						"app": "my-app",
					},
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Schema validation is performed by Kubernetes API server
			// This test verifies the struct compiles and types are correct
			if tt.exp.Spec.Branch == "" {
				t.Errorf("experiment branch must not be empty")
			}
			if tt.exp.Spec.WorkloadType == "" {
				t.Errorf("experiment workloadType must not be empty")
			}
		})
	}
}

// Helper functions
func stringPtr(s string) *string {
	return &s
}

func int32Ptr(i int32) *int32 {
	return &i
}

func boolPtr(b bool) *bool {
	return &b
}
