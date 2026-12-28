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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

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
		namespace = testNamespace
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
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Replicas:     new(int32(2)),
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			By("Creating Experiment resource")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			deploymentName := types.NamespacedName{
				Name:      "test-deployment",
				Namespace: namespace,
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, deploymentName, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying Deployment has correct replicas")
			Expect(*deployment.Spec.Replicas).To(Equal(int32(2)))

			By("Verifying Deployment has correct labels")
			Expect(deployment.Labels).To(HaveKeyWithValue(labelValueExperiment, labelValueTrue))
			Expect(deployment.Labels).To(HaveKeyWithValue("experiment-name", "test-deployment"))
		})

		It("should create a ConfigMap when config is provided", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-with-config",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Config: map[string]string{
						"FEATURE_FLAG": labelValueTrue,
						"LOG_LEVEL":    "debug",
					},
				},
			}

			By("Creating Experiment with config")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying ConfigMap is created")
			configMap := &corev1.ConfigMap{}
			configMapName := types.NamespacedName{
				Name:      "test-with-config-config",
				Namespace: namespace,
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, configMapName, configMap)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying ConfigMap has correct data")
			Expect(configMap.Data).To(HaveKeyWithValue("FEATURE_FLAG", labelValueTrue))
			Expect(configMap.Data).To(HaveKeyWithValue("LOG_LEVEL", "debug"))
		})

		It("should copy pod template from baseline when baselineSelector is provided (3.4)", func() {
			// Create baseline pod
			baselinePod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "production-api-instance-1",
					Namespace: namespace,
					Labels: map[string]string{
						testLabelKey: testAppName,
						"version":    "v1",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  testAppName,
							Image: "mycompany/api:v1.2.3",
							Env: []corev1.EnvVar{
								{
									Name:  "ENVIRONMENT",
									Value: "production",
								},
								{
									Name:  "DB_HOST",
									Value: "prod-db.internal",
								},
							},
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    *resource.NewMilliQuantity(500, resource.DecimalSI),
									corev1.ResourceMemory: *resource.NewQuantity(512*1024*1024, resource.BinarySI),
								},
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    *resource.NewMilliQuantity(1000, resource.DecimalSI),
									corev1.ResourceMemory: *resource.NewQuantity(1024*1024*1024, resource.BinarySI),
								},
							},
						},
					},
				},
			}

			By("Creating baseline production pod")
			Expect(k8sClient.Create(ctx, baselinePod)).Should(Succeed())

			By("Creating Experiment with baselineSelector")
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-baseline-copy",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Replicas:     new(int32(1)),
					BaselineSelector: map[string]string{
						testLabelKey: testAppName,
						"version":    "v1",
					},
				},
			}
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment inherits baseline image")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "test-baseline-copy",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying container image matches baseline")
			Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1))
			Expect(deployment.Spec.Template.Spec.Containers[0].Image).To(Equal("mycompany/api:v1.2.3"))

			By("Verifying environment variables are copied")
			container := deployment.Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(
				HaveField("Name", "ENVIRONMENT")))
			Expect(container.Env).To(ContainElement(
				HaveField("Name", "DB_HOST")))

			By("Verifying resource limits are copied")
			Expect(container.Resources.Limits).NotTo(BeNil())
			Expect(container.Resources.Requests).NotTo(BeNil())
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
					Replicas:     new(int32(3)),
				},
			}

			By("Creating StatefulSet Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying StatefulSet is created")
			statefulSet := &appsv1.StatefulSet{}
			statefulSetName := types.NamespacedName{
				Name:      "test-statefulset",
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
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying status becomes Running")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() experimentalv1.ExperimentPhase {
				_ = k8sClient.Get(ctx, types.NamespacedName{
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
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Config: map[string]string{
						"DEBUG": labelValueTrue,
					},
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying ConfigValid condition is set")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() bool {
				_ = k8sClient.Get(ctx, types.NamespacedName{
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
				_ = k8sClient.Get(ctx, types.NamespacedName{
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
					Name:      testCleanupName,
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating Experiment")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      testCleanupName,
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Disabling Experiment")
			// The controller writes status concurrently, which bumps the
			// resourceVersion, so re-read and retry on conflict.
			Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
				current := &experimentalv1.Experiment{}
				if err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, current); err != nil {
					return err
				}
				enabled := false
				current.Spec.Enabled = &enabled
				return k8sClient.Update(ctx, current)
			})).Should(Succeed())

			By("Verifying Deployment is deleted")
			Eventually(func() bool {
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      testCleanupName,
					Namespace: namespace,
				}, deployment)
				return err != nil
			}, 15*time.Second, 1*time.Second).Should(BeTrue())
		})

		It("should delete Experiment resource when deleted", func() {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-delete",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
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

		It("should refuse a share that takes the host over its budget", func() {
			host := "api.example.com"
			exp1 := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-canary-1",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         "feature/test-1",
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					Traffic:        experimentalv1.TrafficModeSplit,
					Host:           &host,
					TrafficPercent: new(int32(15)),
				},
			}

			createProductionIngress(ctx, host)

			By("Creating first canary experiment")
			Expect(k8sClient.Create(ctx, exp1)).Should(Succeed())
			markWorkloadReady(ctx, k8sClient, types.NamespacedName{Name: exp1.Name, Namespace: namespace})

			By("Waiting for first experiment to reach Running state")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp1.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Creating second experiment with same host, taking the total to 25%")
			exp2 := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-canary-2",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         "feature/test-2",
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					Traffic:        experimentalv1.TrafficModeSplit,
					Host:           &host,
					TrafficPercent: new(int32(10)),
				},
			}
			Expect(k8sClient.Create(ctx, exp2)).Should(Succeed())

			By("Verifying second experiment is refused by the host budget")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp2.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseFailed))

			By("Verifying error message mentions the traffic budget")
			exp2Updated := &experimentalv1.Experiment{}
			_ = k8sClient.Get(ctx, types.NamespacedName{
				Name:      exp2.Name,
				Namespace: namespace,
			}, exp2Updated)
			Expect(exp2Updated.Status.Message).To(ContainSubstring("traffic budget"))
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
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      experimentalv1.TrafficModeNone,
				},
			}

			By("Creating Experiment with traffic: none")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying TrafficServing status")
			Eventually(func() string {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.TrafficServing
			}, 10*time.Second, 1*time.Second).Should(Equal("0%"))
		})

		It("should handle canary split mode traffic (6.4)", func() {
			host := "api-canary.example.com"
			trafficPercent := int32(15)

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-traffic-split",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         testBranch,
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					Traffic:        experimentalv1.TrafficModeSplit,
					Host:           &host,
					TrafficPercent: &trafficPercent,
					Replicas:       new(int32(2)),
				},
			}

			createProductionIngress(ctx, host)

			By("Creating Experiment with traffic: split")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())
			markWorkloadReady(ctx, k8sClient, types.NamespacedName{Name: exp.Name, Namespace: namespace})

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "test-traffic-split",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying Ingress is created for canary")
			ingress := &networkingv1.Ingress{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "test-traffic-split-canary",
					Namespace: namespace,
				}, ingress)
			}, 15*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying TrafficServing shows split percentage")
			updated := &experimentalv1.Experiment{}
			Eventually(func() string {
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.TrafficServing
			}, 10*time.Second, 1*time.Second).Should(Equal("15%"))
			routed := metaFindCondition(updated.Status.Conditions, experimentalv1.ConditionTrafficRouted)
			Expect(routed).NotTo(BeNil())
			Expect(routed.Message).To(ContainSubstring("(backend: nginx)"),
				"the resolved backend is visible on the experiment")

			By("Adjusting traffic percentage live to 20%")
			newPercent := int32(20)
			// The controller writes status concurrently, for example when it first
			// sees the pod counts, so re-read and retry on conflict.
			Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
				current := &experimentalv1.Experiment{}
				if err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, current); err != nil {
					return err
				}
				current.Spec.TrafficPercent = &newPercent
				return k8sClient.Update(ctx, current)
			})).Should(Succeed())

			By("Verifying TrafficServing updated to 20%")
			Eventually(func() string {
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.TrafficServing
			}, 10*time.Second, 1*time.Second).Should(Equal("20%"))
		})

		It("should load-balance traffic in all mode (7.2)", func() {
			By("Creating a baseline production pod for the experiment to join")
			baselineLabels := map[string]string{testLabelKey: "traffic-all-prod"}
			Expect(k8sClient.Create(ctx, newBaselinePod("traffic-all-prod-0", baselineLabels))).Should(Succeed())

			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-traffic-all",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:           testBranch,
					WorkloadType:     experimentalv1.WorkloadTypeDeployment,
					Traffic:          experimentalv1.TrafficModeAll,
					Replicas:         new(int32(2)),
					BaselineSelector: baselineLabels,
				},
			}

			By("Creating Experiment with traffic: all")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying Deployment is created")
			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "test-traffic-all",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Verifying Pod replicas")
			Expect(*deployment.Spec.Replicas).To(Equal(int32(2)))

			By("Verifying experiment enters Running state")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Verifying TrafficServing for all mode (proportional)")
			// Two experiment replicas next to one baseline pod: two thirds of the pool.
			Eventually(func() string {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.TrafficServing
			}, 10*time.Second, 1*time.Second).Should(Equal("67%"))
		})
	})

	Describe("TTL and Auto-Cleanup", func() {

		It("should auto-disable experiment when TTL expires", func() {
			ttl := "5s"
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-ttl-cleanup",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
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
					Name:      "test-ttl-cleanup",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())

			By("Waiting for TTL to expire")
			time.Sleep(6 * time.Second)

			By("Verifying Experiment is auto-disabled")
			updatedExp := &experimentalv1.Experiment{}
			Eventually(func() experimentalv1.ExperimentPhase {
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updatedExp)
				return updatedExp.Status.Phase
			}, 15*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseDisabled))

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
					Branch:         testBranch,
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
					Name:      "test-cluster-targeting",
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
					Branch:         testBranch,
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
					Name:      "test-cluster-match",
					Namespace: namespace,
				}, deployment)
			}, 10*time.Second, 1*time.Second).Should(Succeed())
		})
	})
})
