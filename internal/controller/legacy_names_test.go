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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var _ = Describe("Objects with legacy names", func() {
	It("should delete controlled objects under the doubled prefix and keep the rest", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		key := types.NamespacedName{Name: "test-legacy-names", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), exp) })
		Expect(k8sClient.Get(ctx, key, exp)).To(Succeed())

		// Earlier releases labelled the objects they owned the same way, which is
		// also what puts them in the controller's filtered cache.
		owned := map[string]string{experimentLabelKey: labelValueTrue, experimentNameLabelKey: exp.Name}

		// A Service the experiment controls, under the name earlier releases used.
		legacyKey := types.NamespacedName{Name: legacyNamePrefix + serviceNameFor(exp), Namespace: testNamespace}
		legacy := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: legacyKey.Name, Namespace: legacyKey.Namespace, Labels: owned},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
		}
		Expect(controllerutil.SetControllerReference(exp, legacy, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, legacy)).To(Succeed())

		// A ConfigMap with a legacy name and the same labels that the experiment
		// does not control: only the ownership check keeps it.
		strayKey := types.NamespacedName{Name: legacyNamePrefix + configMapNameFor(exp), Namespace: testNamespace}
		stray := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Name: strayKey.Name, Namespace: strayKey.Namespace, Labels: owned,
		}}
		Expect(k8sClient.Create(ctx, stray)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), stray) })

		expectGone(ctx, &corev1.Service{}, legacyKey)
		Consistently(func() error {
			return k8sClient.Get(ctx, strayKey, &corev1.ConfigMap{})
		}, 2*time.Second, 200*time.Millisecond).Should(Succeed(), "an uncontrolled object must be kept")

	})
})
