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
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var _ = Describe("Experiment pod readiness status", func() {
	It("should write status.podsReady from the workload's ready replicas", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		replicas := int32(2)
		key := types.NamespacedName{Name: "test-pods-ready", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Replicas:     &replicas,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())

		reconciler := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		// The envtest API server runs no kubelet, so the test reports the ready
		// count that a kubelet would.
		dep := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, key, dep)).To(Succeed())
		dep.Status.Replicas = 2
		dep.Status.ReadyReplicas = 1
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		current := &experimentalv1.Experiment{}
		Expect(k8sClient.Get(ctx, key, current)).To(Succeed())
		Expect(current.Status.PodsReady).To(Equal("1/2"))
	})
})
