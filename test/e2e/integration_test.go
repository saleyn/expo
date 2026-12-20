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

package e2e

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var _ = Describe("Experiment Controller Integration Tests", func() {

	var (
		ctx       context.Context
		cancel    context.CancelFunc
		namespace string
	)

	BeforeEach(func() {
		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		namespace = "default"
	})

	AfterEach(func() {
		cancel()
	})

	Describe("Experiment Deployment Creation", func() {

		It("should create a Deployment when Experiment is created", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-deployment",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Replicas:     int32Ptr(2),
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			By("Creating Experiment resource")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			deploymentName := types.NamespacedName{
				Name:      "experiment-test-deployment",
				Namespace: namespace,
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, deploymentName, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying Deployment has correct replicas")
			Expect(*deployment.Spec.Replicas).To(Equal(int32(2)))

			By("Verifying Deployment has correct labels")
			Expect(deployment.Labels).To(HaveKeyWithValue("experiment", "true"))
			Expect(deployment.Labels).To(HaveKeyWithValue("experiment-name", "test-deployment"))
		})

		It("should create a ConfigMap when config is provided", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-with-config",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Config: map[string]string{
						"FEATURE_FLAG": "true",
						"LOG_LEVEL":    "debug",
					},
				},
			}

			By("Creating Experiment with config")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying ConfigMap is created")
			configMap := &corev1.ConfigMap{}
			configMapName := types.NamespacedName{
				Name:      "experiment-test-with-config-config",
				Namespace: namespace,
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, configMapName, configMap)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying ConfigMap has correct data")
			Expect(configMap.Data).To(HaveKeyWithValue("FEATURE_FLAG", "true"))
			Expect(configMap.Data).To(HaveKeyWithValue("LOG_LEVEL", "debug"))
		})
	})

	Describe("Experiment StatefulSet Creation", func() {

		It("should create a StatefulSet when workloadType is StatefulSet", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-statefulset",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/stateful",
					WorkloadType: experimentalv1.WorkloadTypeStatefulSet,
					Replicas:     int32Ptr(3),
				},
			}

			By("Creating StatefulSet Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying StatefulSet is created")
			statefulSet := &appsv1.StatefulSet{}
			statefulSetName := types.NamespacedName{
				Name:      "experiment-test-statefulset",
				Namespace: namespace,
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, statefulSetName, statefulSet)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying StatefulSet has correct replicas")
			Expect(*statefulSet.Spec.Replicas).To(Equal(int32(3)))

			By("Verifying StatefulSet has service name")
			Expect(statefulSet.Spec.ServiceName).NotTo(BeEmpty())
		})
	})

	Describe("Experiment Status Management", func() {

		It("should update status to Running after reconciliation", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-status",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying status becomes Running")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() experimentalv1.ExperimentPhase {
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updatedExp)
				return updatedExp.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))
		})

		It("should set conditions during reconciliation", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-conditions",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Config: map[string]string{
						"DEBUG": "true",
					},
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying ConfigValid condition is set")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() bool {
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updatedExp)
				for _, cond := range updatedExp.Status.Conditions {
					if cond.Type == "ConfigValid" && cond.Status == metav1.ConditionTrue {
						return true
					}
				}
				return false
			}, 10*time.Second, 1*time.Second).Should(BeTrue())

			By("Verifying TrafficRouted condition is set")
			Eventually(func() bool {
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updatedExp)
				for _, cond := range updatedExp.Status.Conditions {
					if cond.Type == "TrafficRouted" && cond.Status == metav1.ConditionTrue {
						return true
					}
				}
				return false
			}, 10*time.Second, 1*time.Second).Should(BeTrue())
		})
	})

	Describe("Experiment Cleanup", func() {

		It("should delete resources when Experiment is disabled", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-cleanup",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "experiment-test-cleanup",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Disabling Experiment")
			enabled := false
			exp.Spec.Enabled = &enabled
			Expect(k8sClient.Update(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is deleted")
			Eventually(func() bool {
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      "experiment-test-cleanup",
					Namespace: namespace,
				}, deployment)
				return err != nil
			}, 10*time.Second, 1*time.Second).Should(BeTrue())
		})

		It("should delete Experiment resource when deleted", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-delete",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Deleting Experiment")
			Expect(k8sClient.Delete(ctx, exp)).Should(Succeed())

			By("Verifying Experiment is deleted")
			deletedExp := &experimentalv1.Experiment{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, deletedExp)
				return err != nil
			}, 10*time.Second, 1*time.Second).Should(BeTrue())
		})
	})

	Describe("Canary Conflict Detection", func() {

		It("should reject canary when host is already in use", func() {
			host := "api.example.com"
			exp1 := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-canary-1",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test-1",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeSplit,
					Host:         &host,
				},
			}

			By("Creating first canary experiment")
			Expect(k8sClient.Create(ctx, exp1)).Should(Succeed())

			By("Waiting for first experiment to reach Running state")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp1.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Creating second experiment with same host")
			exp2 := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-canary-2",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test-2",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeSplit,
					Host:         &host,
				},
			}
			Expect(k8sClient.Create(ctx, exp2)).Should(Succeed())

			By("Verifying second experiment is rejected with conflict error")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp2.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseFailed))

			By("Verifying error message mentions conflict")
			exp2Updated := &experimentalv1.Experiment{}
			k8sClient.Get(ctx, types.NamespacedName{
				Name:      exp2.Name,
				Namespace: namespace,
			}, exp2Updated)
			Expect(exp2Updated.Status.Message).To(ContainSubstring("Canary conflict"))
		})
	})

	Describe("Traffic Mode Handling", func() {

		It("should set TrafficServing to 0% for none mode", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-traffic-none",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			By("Creating Experiment with traffic: none")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying TrafficServing status")
			Eventually(func() string {
				updated := &experimentalv1.Experiment{}
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.TrafficServing
			}, 10*time.Second, 1*time.Second).Should(Equal("0%"))
		})
	})

	Describe("TTL and Auto-Cleanup", func() {

		It("should auto-disable experiment when TTL expires", func() {
			ttl := "1s"
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-ttl-cleanup",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       "feature/test",
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					TTL:          &ttl,
				},
			}

			By("Creating Experiment with 1s TTL")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "experiment-test-ttl-cleanup",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Waiting for TTL to expire")
			time.Sleep(2 * time.Second)

			By("Verifying Experiment is auto-disabled")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() experimentalv1.ExperimentPhase {
				k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updatedExp)
				return updatedExp.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseDisabled))

			By("Verifying message indicates TTL cleanup")
			Expect(updatedExp.Status.Message).To(ContainSubstring("TTL"))
		})
	})

	Describe("Cluster Targeting", func() {

		It("should skip reconciliation when not targeted for cluster", func() {
			clusters := []string{"other-cluster"}
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-cluster-targeting",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         "feature/test",
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					TargetClusters: clusters,
				},
			}

			By("Creating Experiment with wrong target cluster")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is NOT created (not targeted)")
			deployment := &appsv1.Deployment{}
			Consistently(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "experiment-test-cluster-targeting",
					Namespace: namespace,
				}, deployment)
			}, 5*time.Second, 1*time.Second).Should(HaveOccurred())
		})

		It("should reconcile when targeted for this cluster", func() {
			clusters := []string{"default-cluster"}
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-cluster-match",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         "feature/test",
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					TargetClusters: clusters,
				},
			}

			By("Creating Experiment with matching target cluster")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "experiment-test-cluster-match",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())
		})
	})
})

// Helper functions
func int32Ptr(i int32) *int32 {
	return &i
}
