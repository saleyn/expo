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
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// testProdCluster is a configured cluster name used by the reconcile specs.
const testProdCluster = "prod"

// specCondition returns "<status>/<reason>" of the named condition, or "" when
// the condition is not set yet.
func specCondition(ctx context.Context, key types.NamespacedName, condType string) string {
	current := &experimentalv1.Experiment{}
	if err := k8sClient.Get(ctx, key, current); err != nil {
		return ""
	}
	for _, cond := range current.Status.Conditions {
		if cond.Type == condType {
			return string(cond.Status) + "/" + cond.Reason
		}
	}
	return ""
}

// expectGone waits until the object at key no longer exists.
func expectGone(ctx context.Context, obj client.Object, key types.NamespacedName) {
	GinkgoHelper()
	Eventually(func() bool {
		err := k8sClient.Get(ctx, key, obj)
		return apierrors.IsNotFound(err)
	}, 20*time.Second, 200*time.Millisecond).Should(BeTrue(), "%s should be deleted", key)
}

var _ = Describe("Reconcile failure and cleanup paths", func() {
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

	It("should mark the Experiment Failed when its baselineSelector matches no pods", func() {
		key := types.NamespacedName{Name: "test-baseline-none", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:           testBranch,
				WorkloadType:     experimentalv1.WorkloadTypeDeployment,
				Traffic:          experimentalv1.TrafficModeNone,
				BaselineSelector: map[string]string{testLabelKey: "no-such-pods"},
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), exp) })

		Eventually(func() string {
			return specCondition(ctx, key, experimentalv1.ConditionSpecValid)
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("False/BaselineSelectorError"))

		current := &experimentalv1.Experiment{}
		Expect(k8sClient.Get(ctx, key, current)).Should(Succeed())
		Expect(current.Status.Phase).To(Equal(experimentalv1.PhaseFailed))
		Expect(current.Status.Message).To(ContainSubstring("no pods found matching baseline selector"))

		By("checking that no Deployment was created for the failed Experiment")
		err := k8sClient.Get(ctx, key, &appsv1.Deployment{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "unexpected Deployment: %v", err)
	})

	It("should mark the Experiment Failed when it targets a cluster that is not configured", func() {
		experimentalv1.SetValidClusterNames([]string{testProdCluster})
		DeferCleanup(func() { experimentalv1.SetValidClusterNames(nil) })

		key := types.NamespacedName{Name: "test-unknown-cluster", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:         testBranch,
				WorkloadType:   experimentalv1.WorkloadTypeDeployment,
				Traffic:        experimentalv1.TrafficModeNone,
				TargetClusters: []string{testUnknownCluster},
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), exp) })

		Eventually(func() string {
			return specCondition(ctx, key, experimentalv1.ConditionSpecValid)
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("False/ClusterTargetingError"))

		current := &experimentalv1.Experiment{}
		Expect(k8sClient.Get(ctx, key, current)).Should(Succeed())
		Expect(current.Status.Phase).To(Equal(experimentalv1.PhaseFailed))
		Expect(current.Status.Message).To(ContainSubstring(testUnknownCluster))
	})

	It("should remove the StatefulSet, ConfigMap, canary Ingress and Service when a StatefulSet Experiment is disabled", func() {
		key := types.NamespacedName{Name: "test-sts-disable", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeStatefulSet,
				Traffic:      experimentalv1.TrafficModeSplit,
				Host:         new("sts-disable.example.test"),
				Config:       map[string]string{"MODE": "sts"},
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), exp) })

		configKey := types.NamespacedName{Name: "experiment-" + key.Name + "-config", Namespace: testNamespace}
		ingressKey := types.NamespacedName{Name: "experiment-" + key.Name + "-canary", Namespace: testNamespace}
		serviceKey := types.NamespacedName{Name: "experiment-" + key.Name + "-svc", Namespace: testNamespace}

		By("waiting for the resources of the enabled Experiment")
		Eventually(func() error {
			return k8sClient.Get(ctx, key, &appsv1.StatefulSet{})
		}, 20*time.Second, 200*time.Millisecond).Should(Succeed())
		Eventually(func() error {
			return k8sClient.Get(ctx, configKey, &corev1.ConfigMap{})
		}, 20*time.Second, 200*time.Millisecond).Should(Succeed())
		Eventually(func() error {
			return k8sClient.Get(ctx, ingressKey, &networkingv1.Ingress{})
		}, 20*time.Second, 200*time.Millisecond).Should(Succeed())
		Eventually(func() error {
			return k8sClient.Get(ctx, serviceKey, &corev1.Service{})
		}, 20*time.Second, 200*time.Millisecond).Should(Succeed())

		By("disabling the Experiment")
		Eventually(func() error {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return err
			}
			current.Spec.Enabled = new(false)
			return k8sClient.Update(ctx, current)
		}, 15*time.Second, 200*time.Millisecond).Should(Succeed())

		By("checking that the Experiment is Disabled and every owned resource is gone")
		Eventually(func() experimentalv1.ExperimentPhase {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return ""
			}
			return current.Status.Phase
		}, 20*time.Second, 200*time.Millisecond).Should(Equal(experimentalv1.PhaseDisabled))
		expectGone(ctx, &appsv1.StatefulSet{}, key)
		expectGone(ctx, &corev1.ConfigMap{}, configKey)
		expectGone(ctx, &networkingv1.Ingress{}, ingressKey)
		expectGone(ctx, &corev1.Service{}, serviceKey)
	})

	Context("cluster name lookup", func() {
		const clusterInfoNamespace = "expo-system"

		BeforeEach(func() {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: clusterInfoNamespace}}
			if err := k8sClient.Create(ctx, ns); err != nil && !apierrors.IsAlreadyExists(err) {
				Expect(err).NotTo(HaveOccurred())
			}
		})

		It("should use CLUSTER_NAME, then the expo-system cluster-info ConfigMap, then the default", func() {
			prev, hadPrev := os.LookupEnv("CLUSTER_NAME")
			DeferCleanup(func() {
				if hadPrev {
					_ = os.Setenv("CLUSTER_NAME", prev)
				} else {
					_ = os.Unsetenv("CLUSTER_NAME")
				}
			})
			_ = os.Unsetenv("CLUSTER_NAME")

			info := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: "cluster-info", Namespace: clusterInfoNamespace},
				Data:       map[string]string{"cluster-name": "lab-east"},
			}
			Expect(k8sClient.Create(ctx, info)).Should(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), info) })

			Expect(getClusterName(ctx, k8sClient)).To(Equal("lab-east"))

			Expect(os.Setenv("CLUSTER_NAME", "from-env")).To(Succeed())
			Expect(getClusterName(ctx, k8sClient)).To(Equal("from-env"))
			Expect(os.Unsetenv("CLUSTER_NAME")).To(Succeed())

			Expect(k8sClient.Delete(ctx, info)).To(Succeed())
			expectGone(ctx, &corev1.ConfigMap{}, types.NamespacedName{Name: "cluster-info", Namespace: clusterInfoNamespace})
			Expect(getClusterName(ctx, k8sClient)).To(Equal("default-cluster"))
		})
	})
})
