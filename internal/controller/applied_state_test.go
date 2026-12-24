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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// countingClient counts server-side apply calls, so a spec can tell whether
// applyOwned sent an apply or skipped it.
type countingClient struct {
	client.Client
	applies int
}

func (c *countingClient) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	c.applies++
	return c.Client.Apply(ctx, obj, opts...)
}

var _ = Describe("Skipping unchanged applies", func() {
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

	It("should skip an unchanged apply and apply again after a change or an external edit", func() {
		// A disabled owner: the running controller only cleans up names derived
		// from it, so it never touches the probe ConfigMap below.
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "test-apply-skip", Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Enabled:      new(false),
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		counting := &countingClient{Client: k8sClient}
		reconciler := &ExperimentReconciler{Client: counting, Scheme: scheme.Scheme}

		probeKey := types.NamespacedName{Name: "apply-skip-probe", Namespace: testNamespace}
		desired := func(value string) *corev1.ConfigMap {
			return &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      probeKey.Name,
					Namespace: probeKey.Namespace,
					Labels:    map[string]string{experimentLabelKey: labelValueTrue},
				},
				Data: map[string]string{"key": value},
			}
		}
		probeValue := func() string {
			cm := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, probeKey, cm)).Should(Succeed())
			return cm.Data["key"]
		}
		DeferCleanup(func() {
			_ = k8sClient.Delete(context.Background(), desired(""))
		})

		By("Applying the ConfigMap for the first time")
		Expect(reconciler.applyOwned(ctx, exp, desired("a"))).Should(Succeed())
		Expect(counting.applies).To(Equal(1))

		By("Skipping an apply with the same desired state")
		Expect(reconciler.applyOwned(ctx, exp, desired("a"))).Should(Succeed())
		Expect(counting.applies).To(Equal(1))

		By("Applying when the desired state changes")
		Expect(reconciler.applyOwned(ctx, exp, desired("b"))).Should(Succeed())
		Expect(counting.applies).To(Equal(2))
		Expect(probeValue()).To(Equal("b"))

		By("Applying again after someone else edits the object")
		Eventually(func() error {
			cm := &corev1.ConfigMap{}
			if err := k8sClient.Get(ctx, probeKey, cm); err != nil {
				return err
			}
			cm.Data["key"] = "edited"
			return k8sClient.Update(ctx, cm)
		}, 10*time.Second, 200*time.Millisecond).Should(Succeed())

		Expect(reconciler.applyOwned(ctx, exp, desired("b"))).Should(Succeed())
		Expect(counting.applies).To(Equal(3))
		Expect(probeValue()).To(Equal("b"))
	})

	It("should restore a Deployment that someone edits directly", func() {
		key := types.NamespacedName{Name: "test-drift-restore", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Replicas:     new(int32(1)),
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		replicas := func() int32 {
			deployment := &appsv1.Deployment{}
			if err := k8sClient.Get(ctx, key, deployment); err != nil || deployment.Spec.Replicas == nil {
				return -1
			}
			return *deployment.Spec.Replicas
		}
		Eventually(replicas, 15*time.Second, 200*time.Millisecond).Should(Equal(int32(1)))

		By("Scaling the Deployment outside the controller")
		Eventually(func() error {
			deployment := &appsv1.Deployment{}
			if err := k8sClient.Get(ctx, key, deployment); err != nil {
				return err
			}
			deployment.Spec.Replicas = new(int32(3))
			return k8sClient.Update(ctx, deployment)
		}, 10*time.Second, 200*time.Millisecond).Should(Succeed())

		By("Waiting for the controller to restore the replica count")
		Eventually(replicas, 15*time.Second, 200*time.Millisecond).Should(Equal(int32(1)))
	})
})
