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
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// failingReconciler returns a reconciler whose client fails the calls that
// funcs overrides. Every other call reaches the envtest API server.
func failingReconciler(funcs interceptor.Funcs) *ExperimentReconciler {
	base, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	return &ExperimentReconciler{
		Client: interceptor.NewClient(base, funcs),
		Scheme: scheme.Scheme,
	}
}

var errInjected = errors.New("injected failure")

var _ = Describe("Experiment controller error paths", func() {
	var created []string

	newExperiment := func(name string) types.NamespacedName {
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       "feature/errors",
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic:      experimentalv1.TrafficModeNone,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		created = append(created, name)
		return types.NamespacedName{Name: name, Namespace: testNamespace}
	}

	AfterEach(func() {
		for _, name := range created {
			exp := &experimentalv1.Experiment{}
			key := types.NamespacedName{Name: name, Namespace: testNamespace}
			if err := k8sClient.Get(ctx, key, exp); err == nil {
				Expect(k8sClient.Delete(ctx, exp)).To(Succeed())
			}
		}
		created = nil
	})

	It("returns the error when the Experiment cannot be read", func() {
		key := newExperiment("err-get")
		r := failingReconciler(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey,
				obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*experimentalv1.Experiment); ok {
					return errInjected
				}
				return c.Get(ctx, k, obj, opts...)
			},
		})

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).To(MatchError(errInjected))
	})

	It("returns the error when the workload apply fails", func() {
		key := newExperiment("err-apply")
		r := failingReconciler(interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch,
				obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				return errInjected
			},
		})

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).To(HaveOccurred())
	})

	It("returns the error when the status write fails", func() {
		key := newExperiment("err-status")
		r := failingReconciler(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client,
				sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return errInjected
			},
			SubResourcePatch: func(ctx context.Context, c client.Client,
				sub string, obj client.Object, patch client.Patch,
				opts ...client.SubResourcePatchOption) error {
				return errInjected
			},
		})

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).To(HaveOccurred())
	})
})
