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
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var _ = Describe("Owned resources", func() {
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)

	BeforeEach(func() {
		ctx, cancel = context.WithTimeout(context.Background(), 60*time.Second)
	})

	AfterEach(func() {
		cancel()
	})

	It("should set the Experiment as the controller owner of its Deployment", func() {
		key := types.NamespacedName{Name: "test-owner-ref", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		// envtest runs no garbage collector, so this checks the owner reference
		// that lets a real cluster delete the Deployment with its Experiment.
		deployment := &appsv1.Deployment{}
		Eventually(func() error {
			return k8sClient.Get(ctx, key, deployment)
		}, 15*time.Second, 200*time.Millisecond).Should(Succeed())

		owner := metav1.GetControllerOf(deployment)
		Expect(owner).NotTo(BeNil())
		Expect(owner.Kind).To(Equal("Experiment"))
		Expect(owner.Name).To(Equal(exp.Name))
		Expect(owner.UID).To(Equal(exp.UID))
	})

	It("should update the canary weight when trafficPercent changes", func() {
		host := "weight-update.example.com"
		key := types.NamespacedName{Name: "test-weight-update", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:         testBranch,
				WorkloadType:   experimentalv1.WorkloadTypeDeployment,
				Traffic:        experimentalv1.TrafficModeSplit,
				Host:           &host,
				TrafficPercent: new(int32(10)),
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		markWorkloadReady(ctx, k8sClient, key)

		ingressKey := types.NamespacedName{Name: "test-weight-update-canary", Namespace: testNamespace}
		canaryWeight := func() string {
			ingress := &networkingv1.Ingress{}
			if err := k8sClient.Get(ctx, ingressKey, ingress); err != nil {
				return ""
			}
			return ingress.Annotations["nginx.ingress.kubernetes.io/canary-weight"]
		}
		Eventually(canaryWeight, 15*time.Second, 200*time.Millisecond).Should(Equal("10"))

		By("Raising trafficPercent to 20, the most one host can take")
		Eventually(func() error {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return err
			}
			current.Spec.TrafficPercent = new(int32(20))
			return k8sClient.Update(ctx, current)
		}, 10*time.Second, 200*time.Millisecond).Should(Succeed())

		Eventually(canaryWeight, 15*time.Second, 200*time.Millisecond).Should(Equal("20"))
	})

	It("should use a 1% canary weight when split mode sets no trafficPercent", func() {
		host := "default-weight.example.com"
		key := types.NamespacedName{Name: "test-default-weight", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic:      experimentalv1.TrafficModeSplit,
				Host:         &host,
			},
		}
		createProductionIngress(ctx, host)
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		markWorkloadReady(ctx, k8sClient, key)

		ingressKey := types.NamespacedName{Name: "test-default-weight-canary", Namespace: testNamespace}
		Eventually(func() string {
			ingress := &networkingv1.Ingress{}
			if err := k8sClient.Get(ctx, ingressKey, ingress); err != nil {
				return ""
			}
			return ingress.Annotations["nginx.ingress.kubernetes.io/canary-weight"]
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("1"))

		stored := &experimentalv1.Experiment{}
		Eventually(func() string {
			if err := k8sClient.Get(ctx, key, stored); err != nil {
				return ""
			}
			return stored.Status.TrafficServing
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("1%"))
		Expect(stored.Spec.TrafficPercent).To(BeNil(), "the API server must not fill in a default")
	})

	It("should remove the canary Ingress and Service when the Experiment is disabled", func() {
		host := "disable-cleanup.example.com"
		key := types.NamespacedName{Name: "test-disable-canary", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:         testBranch,
				WorkloadType:   experimentalv1.WorkloadTypeDeployment,
				Traffic:        experimentalv1.TrafficModeSplit,
				Host:           &host,
				TrafficPercent: new(int32(20)),
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		markWorkloadReady(ctx, k8sClient, key)

		ingressKey := types.NamespacedName{Name: "test-disable-canary-canary", Namespace: testNamespace}
		serviceKey := types.NamespacedName{Name: "test-disable-canary-svc", Namespace: testNamespace}
		Eventually(func() error {
			return k8sClient.Get(ctx, ingressKey, &networkingv1.Ingress{})
		}, 15*time.Second, 200*time.Millisecond).Should(Succeed())

		By("Disabling the Experiment")
		Eventually(func() error {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return err
			}
			current.Spec.Enabled = new(false)
			return k8sClient.Update(ctx, current)
		}, 10*time.Second, 200*time.Millisecond).Should(Succeed())

		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, ingressKey, &networkingv1.Ingress{}))
		}, 15*time.Second, 200*time.Millisecond).Should(BeTrue())
		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, serviceKey, &corev1.Service{}))
		}, 15*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
})
