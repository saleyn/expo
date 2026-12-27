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
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	"github.com/saleyn/expo/internal/webhook"
)

var _ = Describe("Webhook Integration Tests", func() {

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

	Describe("Branch Deletion Events", func() {

		It("should disable experiments when branch is deleted", func() {
			branch := "feature/test-branch"

			// Create experiment
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-webhook-disable",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       branch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
				},
			}

			By("Creating experiment for branch")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying experiment is running")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Simulating branch deletion webhook event")
			handler := webhook.NewExperimentHandler(k8sClient)
			pushEvent := &webhook.PushEvent{
				Repository: webhook.Repository{
					FullName: testImageRepo,
				},
				Ref:     fmt.Sprintf("refs/heads/%s", branch),
				Deleted: true,
			}

			Expect(handler.HandlePush(pushEvent)).Should(Succeed())

			By("Verifying experiment is disabled")
			Eventually(func() bool {
				updated := &experimentalv1.Experiment{}
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				if err != nil {
					return false
				}
				enabled := updated.Spec.Enabled != nil && *updated.Spec.Enabled
				return !enabled && updated.Status.Phase == experimentalv1.PhaseDisabled
			}, 10*time.Second, 1*time.Second).Should(BeTrue())

			By("Verifying message indicates webhook cleanup")
			updated := &experimentalv1.Experiment{}
			_ = k8sClient.Get(ctx, types.NamespacedName{
				Name:      exp.Name,
				Namespace: namespace,
			}, updated)
			Expect(updated.Status.Message).To(ContainSubstring("branch"))
			Expect(updated.Status.Message).To(ContainSubstring("deleted"))
		})
	})

	Describe("Pull Request Merge Events", func() {

		It("should disable experiments with disableOnMerge on PR close", func() {
			branch := "feature/auto-disable"

			// Create experiment with disableOnMerge
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-webhook-merge",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:         branch,
					WorkloadType:   experimentalv1.WorkloadTypeDeployment,
					DisableOnMerge: new(true),
				},
			}

			By("Creating experiment with disableOnMerge")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying experiment is running")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Simulating PR merge webhook event")
			handler := webhook.NewExperimentHandler(k8sClient)
			prEvent := &webhook.PullRequestEvent{
				Repository: webhook.Repository{
					FullName: testImageRepo,
				},
				Action: pullRequestClosed,
				PullRequest: webhook.PullRequest{
					Head: webhook.Branch{
						Ref: branch,
					},
					State:  pullRequestClosed,
					Merged: true,
				},
			}

			Expect(handler.HandlePullRequest(prEvent)).Should(Succeed())

			By("Verifying experiment is disabled on merge")
			Eventually(func() bool {
				updated := &experimentalv1.Experiment{}
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				if err != nil {
					return false
				}
				enabled := updated.Spec.Enabled != nil && *updated.Spec.Enabled
				return !enabled && updated.Status.Phase == experimentalv1.PhaseDisabled
			}, 10*time.Second, 1*time.Second).Should(BeTrue())

			By("Verifying message indicates merge cleanup")
			updated := &experimentalv1.Experiment{}
			_ = k8sClient.Get(ctx, types.NamespacedName{
				Name:      exp.Name,
				Namespace: namespace,
			}, updated)
			Expect(updated.Status.Message).To(ContainSubstring("merged"))
		})

		It("should NOT disable experiments without disableOnMerge flag", func() {
			branch := "feature/keep-running"

			// Create experiment WITHOUT disableOnMerge
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-webhook-no-merge",
					Namespace: namespace,
				},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       branch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					// DisableOnMerge not set (defaults to false)
				},
			}

			By("Creating experiment without disableOnMerge")
			Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

			By("Verifying experiment is running")
			Eventually(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 10*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))

			By("Simulating PR merge webhook event")
			handler := webhook.NewExperimentHandler(k8sClient)
			prEvent := &webhook.PullRequestEvent{
				Repository: webhook.Repository{
					FullName: testImageRepo,
				},
				Action: pullRequestClosed,
				PullRequest: webhook.PullRequest{
					Head: webhook.Branch{
						Ref: branch,
					},
					State: pullRequestClosed,
				},
			}

			Expect(handler.HandlePullRequest(prEvent)).Should(Succeed())

			By("Verifying experiment is still running (not disabled)")
			Consistently(func() experimentalv1.ExperimentPhase {
				updated := &experimentalv1.Experiment{}
				_ = k8sClient.Get(ctx, types.NamespacedName{
					Name:      exp.Name,
					Namespace: namespace,
				}, updated)
				return updated.Status.Phase
			}, 5*time.Second, 1*time.Second).Should(Equal(experimentalv1.PhaseRunning))
		})
	})

	Describe("Webhook Event Parsing", func() {

		It("should parse GitHub push event correctly", func() {
			event := &webhook.PushEvent{
				Repository: webhook.Repository{
					FullName: testImageRepo,
				},
				Ref:     "refs/heads/feature/checkout-v2",
				Deleted: true,
			}

			branch := webhook.BranchFromRef(event.Ref)
			Expect(branch).To(Equal("feature/checkout-v2"))
			Expect(event.Deleted).To(BeTrue())
		})

		It("should parse GitHub PR event correctly", func() {
			event := &webhook.PullRequestEvent{
				Repository: webhook.Repository{
					FullName: testImageRepo,
				},
				Action: pullRequestClosed,
				PullRequest: webhook.PullRequest{
					Head: webhook.Branch{
						Ref: "feature/payment-retry",
					},
					State: pullRequestClosed,
				},
			}

			Expect(event.Action).To(Equal(pullRequestClosed))
			Expect(event.PullRequest.Head.Ref).To(Equal("feature/payment-retry"))
		})

		It("should convert webhook JSON to events", func() {
			jsonData := []byte(`{
				"repository": {"full_name": "mycompany/api"},
				"ref": "refs/heads/feature/test",
				"deleted": true
			}`)

			var event webhook.PushEvent
			Expect(json.Unmarshal(jsonData, &event)).Should(Succeed())
			Expect(event.Repository.FullName).To(Equal(testImageRepo))
			Expect(event.Deleted).To(BeTrue())
		})
	})
})

// Helper function
