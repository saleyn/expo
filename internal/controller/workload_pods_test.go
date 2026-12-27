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
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// The manager's cache may not hold a workload that was just created. Whether a
// test with a real cache meets that moment depends on timing, so this test
// states each case itself.
func TestWorkloadPods(t *testing.T) {
	three := int32(3)
	for _, kind := range []experimentalv1.WorkloadType{
		experimentalv1.WorkloadTypeDeployment,
		experimentalv1.WorkloadTypeStatefulSet,
	} {
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "exp-pods", Namespace: testNamespace},
			Spec:       experimentalv1.ExperimentSpec{WorkloadType: kind},
		}
		scaled := readyWorkload(exp)
		switch w := scaled.(type) {
		case *appsv1.Deployment:
			w.Spec.Replicas = &three
			w.Status.ObservedGeneration = 0
		case *appsv1.StatefulSet:
			w.Spec.Replicas = &three
			w.Status.ObservedGeneration = 0
		}

		for _, tc := range []struct {
			name     string
			workload client.Object
			want     workloadPods
			wantOK   bool
		}{
			{name: "not in the cache"},
			{name: "default replicas", workload: readyWorkload(exp),
				want: workloadPods{ready: 1, desired: 1, rolledOut: true}, wantOK: true},
			{name: "spec not observed yet", workload: scaled,
				want: workloadPods{ready: 1, desired: 3}, wantOK: true},
		} {
			t.Run(string(kind)+" "+tc.name, func(t *testing.T) {
				builder := fake.NewClientBuilder().WithScheme(statusScheme(t))
				if tc.workload != nil {
					builder = builder.WithObjects(tc.workload)
				}
				r := &ExperimentReconciler{Client: builder.Build()}

				got, ok := r.workloadPods(t.Context(), exp)
				if ok != tc.wantOK || got != tc.want {
					t.Errorf("workloadPods() = %+v, %v; want %+v, %v", got, ok, tc.want, tc.wantOK)
				}
			})
		}
	}
}
