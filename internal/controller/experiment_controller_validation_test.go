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

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestValidateBaselineSelector tests baseline pod selection validation
func TestValidateBaselineSelector(t *testing.T) {
	tests := []struct {
		name          string
		selector      map[string]string
		existingPods  int
		shouldFail    bool
		errorContains string
	}{
		{
			name:         "no selector specified - should pass",
			selector:     map[string]string{},
			existingPods: 0,
			shouldFail:   false,
		},
		{
			name:         "selector matches one pod - should pass",
			selector:     map[string]string{testLabelKey: testAppValue},
			existingPods: 1,
			shouldFail:   false,
		},
		{
			name:         "selector matches multiple pods - should pass",
			selector:     map[string]string{testLabelKey: testAppValue},
			existingPods: 3,
			shouldFail:   false,
		},
		{
			name:          "selector matches no pods - should fail",
			selector:      map[string]string{testLabelKey: testUnknownCluster},
			existingPods:  0,
			shouldFail:    true,
			errorContains: "no pods found matching baseline selector",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = experimentalv1.AddToScheme(scheme)

			objs := []client.Object{}

			// Create pods with the label
			for i := 0; i < tt.existingPods; i++ {
				pod := &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pod-" + string(rune(i)),
						Namespace: testNamespace,
						Labels:    map[string]string{testLabelKey: testAppValue},
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:  testLabelKey,
								Image: "busybox:latest",
							},
						},
					},
				}
				objs = append(objs, pod)
			}

			fakeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(objs...).
				Build()

			reconciler := &ExperimentReconciler{
				Client: fakeClient,
				Scheme: scheme,
			}

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp",
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					BaselineSelector: tt.selector,
				},
			}

			_, err := reconciler.validateBaselineSelector(context.Background(), exp)

			if tt.shouldFail && err == nil {
				t.Errorf("Expected error but got none")
			}
			if !tt.shouldFail && err != nil {
				t.Errorf("Expected no error but got: %v", err)
			}
			if tt.shouldFail && tt.errorContains != "" && err != nil {
				if !contains(err.Error(), tt.errorContains) {
					t.Errorf("Expected error containing '%s', got: %v", tt.errorContains, err)
				}
			}
		})
	}
}

// TestValidateClusterTargeting tests cluster targeting validation
func TestValidateClusterTargeting(t *testing.T) {
	tests := []struct {
		name           string
		targetClusters []string
		shouldFail     bool
		errorContains  string
	}{
		{
			name:           "no target clusters specified - should pass",
			targetClusters: []string{},
			shouldFail:     false,
		},
		{
			name:           "current cluster in targets - should pass",
			targetClusters: []string{"staging-eu", "default-cluster", "staging-us"},
			shouldFail:     false,
		},
		{
			name:           "current cluster not in targets - should fail",
			targetClusters: []string{"staging-eu", "production"},
			shouldFail:     true,
			errorContains:  "does not target this cluster",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = experimentalv1.AddToScheme(scheme)

			fakeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			reconciler := &ExperimentReconciler{
				Client: fakeClient,
				Scheme: scheme,
			}

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exp",
					Namespace: testNamespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					TargetClusters: tt.targetClusters,
				},
			}

			err := reconciler.validateClusterTargeting(context.Background(), exp)

			if tt.shouldFail && err == nil {
				t.Errorf("Expected error but got none")
			}
			if !tt.shouldFail && err != nil {
				t.Errorf("Expected no error but got: %v", err)
			}
			if tt.shouldFail && tt.errorContains != "" && err != nil {
				if !contains(err.Error(), tt.errorContains) {
					t.Errorf("Expected error containing '%s', got: %v", tt.errorContains, err)
				}
			}
		})
	}
}

// Helper function to check if a string contains a substring
func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
