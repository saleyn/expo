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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// newBaselinePod returns a minimal production pod with the given labels.
func newBaselinePod(name string, podLabels map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace, Labels: podLabels},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "app", Image: "registry.example.com/app:stable"}},
		},
	}
}

var _ = Describe("Baseline templates", func() {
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

	It("should drop runtime pod fields and apply the experiment image", func() {
		podLabels := map[string]string{testLabelKey: "runtime-prod"}
		baseline := newBaselinePod("runtime-prod-0", podLabels)
		baseline.Spec.NodeName = "node-a"
		baseline.Spec.ServiceAccountName = "default"
		baseline.Spec.Priority = new(int32(0))
		tokenSource := corev1.VolumeProjection{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"}}
		baseline.Spec.Volumes = []corev1.Volume{
			{Name: "kube-api-access-abcde", VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{tokenSource}},
			}},
			{Name: "cache", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		}
		baseline.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{
			{Name: "kube-api-access-abcde", MountPath: "/var/run/secrets/kubernetes.io/serviceaccount", ReadOnly: true},
			{Name: "cache", MountPath: "/cache"},
		}
		Expect(k8sClient.Create(ctx, baseline)).Should(Succeed())

		image := "registry.example.com/app:feature"
		key := types.NamespacedName{Name: "test-baseline-runtime", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:           testBranch,
				WorkloadType:     experimentalv1.WorkloadTypeDeployment,
				Image:            &image,
				BaselineSelector: podLabels,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		deployment := &appsv1.Deployment{}
		Eventually(func() error {
			return k8sClient.Get(ctx, key, deployment)
		}, 15*time.Second, 200*time.Millisecond).Should(Succeed())

		Expect(deployment.Labels).To(HaveKeyWithValue(labelManagedBy, labelValueExpo))
		Expect(deployment.Spec.Template.Labels).To(HaveKeyWithValue(labelManagedBy, labelValueExpo))
		Expect(deployment.Spec.Selector.MatchLabels).NotTo(HaveKey(labelManagedBy), "the immutable selector must not change")
		spec := deployment.Spec.Template.Spec
		Expect(spec.NodeName).To(BeEmpty(), "experiment pods must not be pinned to the baseline pod's node")
		Expect(spec.Priority).To(BeNil())
		volumeNames := make([]string, 0, len(spec.Volumes))
		for _, v := range spec.Volumes {
			volumeNames = append(volumeNames, v.Name)
		}
		Expect(volumeNames).To(ConsistOf("cache"))
		Expect(spec.Containers[0].VolumeMounts).To(HaveLen(1))
		Expect(spec.Containers[0].VolumeMounts[0].Name).To(Equal("cache"))
		Expect(spec.Containers[0].Image).To(Equal(image))
	})

	It("should join the baseline pool and report its share in all mode", func() {
		podLabels := map[string]string{testLabelKey: "pool-prod"}
		for _, name := range []string{"pool-prod-0", "pool-prod-1"} {
			Expect(k8sClient.Create(ctx, newBaselinePod(name, podLabels))).Should(Succeed())
		}

		key := types.NamespacedName{Name: "test-all-pool", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:           testBranch,
				WorkloadType:     experimentalv1.WorkloadTypeDeployment,
				Traffic:          experimentalv1.TrafficModeAll,
				Replicas:         new(int32(2)),
				BaselineSelector: podLabels,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		deployment := &appsv1.Deployment{}
		Eventually(func() error {
			return k8sClient.Get(ctx, key, deployment)
		}, 15*time.Second, 200*time.Millisecond).Should(Succeed())
		templateLabels := deployment.Spec.Template.Labels
		Expect(templateLabels).To(HaveKeyWithValue(testLabelKey, "pool-prod"))
		Expect(templateLabels).To(HaveKeyWithValue(experimentLabelKey, labelValueTrue))

		// Two experiment replicas next to two baseline pods: half the pool.
		Eventually(func() string {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return ""
			}
			return current.Status.TrafficServing
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("50%"))
	})

	It("should reject all mode without a baselineSelector", func() {
		key := types.NamespacedName{Name: "test-all-no-baseline", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic:      experimentalv1.TrafficModeAll,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		Eventually(func() string {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return ""
			}
			for _, cond := range current.Status.Conditions {
				if cond.Type == experimentalv1.ConditionSpecValid {
					return string(cond.Status) + "/" + cond.Reason
				}
			}
			return ""
		}, 15*time.Second, 200*time.Millisecond).Should(Equal("False/TrafficModeError"))
	})

	It("should not select experiment pods as baseline pods", func() {
		exp := &experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{
			BaselineSelector: map[string]string{testLabelKey: testBaselineApp},
		}}
		selector, err := baselineLabelSelector(exp)
		Expect(err).NotTo(HaveOccurred())
		Expect(selector.Matches(labels.Set{testLabelKey: testBaselineApp})).To(BeTrue())
		Expect(selector.Matches(labels.Set{testLabelKey: testBaselineApp, experimentLabelKey: labelValueTrue})).To(BeFalse())
	})

	It("should add baseline labels to pod templates only in all mode", func() {
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "checkout-exp"},
			Spec: experimentalv1.ExperimentSpec{
				Traffic: experimentalv1.TrafficModeAll,
				BaselineSelector: map[string]string{
					labelAppName:       testBaselineApp,
					labelManagedBy:     "Helm",
					experimentLabelKey: "false",
				},
			},
		}
		base := ownedLabels(exp)

		got := podTemplateLabels(exp, base)
		Expect(got).To(HaveKeyWithValue(labelAppName, testBaselineApp), "a baseline label overrides the controller's app label")
		Expect(got).To(HaveKeyWithValue(experimentLabelKey, labelValueTrue), "the experiment label is kept")
		Expect(got).To(HaveKeyWithValue(experimentNameLabelKey, "checkout-exp"))
		Expect(got).To(HaveKeyWithValue(labelManagedBy, labelValueExpo), "the managed-by label is kept")
		Expect(base).To(HaveKeyWithValue(labelAppName, labelValueExperiment), "the input map is not modified")

		exp.Spec.Traffic = experimentalv1.TrafficModeSplit
		Expect(podTemplateLabels(exp, base)).To(Equal(base))
	})
})
