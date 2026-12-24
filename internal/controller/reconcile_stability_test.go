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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// These specs guard against the controller rewriting an idle Experiment on
// every pass. Each status write bumps the object's resourceVersion, and a
// resourceVersion change re-triggers reconciliation, so a stable Experiment
// must show the same resourceVersion over time.
var _ = Describe("Reconcile stability", func() {
	It("should not rewrite an idle Experiment after it reaches Running", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		key := types.NamespacedName{Name: "test-idle-stable", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic:      experimentalv1.TrafficModeNone,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		By("Waiting for the Experiment to reach Running")
		Eventually(func() experimentalv1.ExperimentPhase {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return ""
			}
			return current.Status.Phase
		}, 30*time.Second, 200*time.Millisecond).Should(Equal(experimentalv1.PhaseRunning))

		// Let the controller settle, then check that nothing else writes the object.
		time.Sleep(2 * time.Second)

		resourceVersion := func() string {
			current := &experimentalv1.Experiment{}
			Expect(k8sClient.Get(ctx, key, current)).Should(Succeed())
			return current.ResourceVersion
		}

		By("Checking that the resourceVersion stays fixed while the Experiment is idle")
		initial := resourceVersion()
		Consistently(resourceVersion, 5*time.Second, 500*time.Millisecond).Should(Equal(initial))
	})
})
