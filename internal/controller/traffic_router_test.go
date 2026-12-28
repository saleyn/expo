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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// recordingRouter is a TrafficRouter that records its calls.
type recordingRouter struct {
	reconciled, cleaned []string
	err                 error
}

func (f *recordingRouter) Name() string { return "fake" }

func (f *recordingRouter) ReconcileSplit(_ context.Context, exp *experimentalv1.Experiment) error {
	f.reconciled = append(f.reconciled, exp.Name)
	return f.err
}

func (f *recordingRouter) CleanupSplit(_ context.Context, exp *experimentalv1.Experiment) error {
	f.cleaned = append(f.cleaned, exp.Name)
	return f.err
}

var _ = Describe("Traffic router", func() {
	It("should default to the ingress-nginx router", func() {
		Expect((&ExperimentReconciler{}).trafficRouter().Name()).To(Equal(TrafficBackendNginx))
	})

	It("should hand split routing and its cleanup to the configured router", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		// The stored experiment stays in none mode, so the suite's own manager
		// never routes it; split is set only on the in-memory copy below.
		key := types.NamespacedName{Name: "test-traffic-router", Namespace: testNamespace}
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
		exp.Spec.Traffic = experimentalv1.TrafficModeSplit
		exp.Spec.Host = new("router.example.com")

		router := &recordingRouter{}
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), Router: router}

		Expect(r.reconcileSplitMode(ctx, exp)).To(Succeed())
		Expect(router.reconciled).To(Equal([]string{key.Name}))
		svcKey := types.NamespacedName{Name: serviceNameFor(exp), Namespace: testNamespace}
		Expect(k8sClient.Get(ctx, svcKey, &corev1.Service{})).To(Succeed(),
			"the reconciler creates the experiment Service for every backend")
		err := k8sClient.Get(ctx, types.NamespacedName{Name: ingressNameFor(exp), Namespace: testNamespace}, &networkingv1.Ingress{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "only the router creates routing objects")

		Expect(r.cleanupResources(ctx, exp)).To(Succeed())
		Expect(router.cleaned).To(Equal([]string{key.Name}))
		expectGone(ctx, &corev1.Service{}, svcKey)
	})

	It("should refuse a split field the backend cannot honor before creating anything", func() {
		saved := experimentalv1.BackendSpecificFields
		DeferCleanup(func() { experimentalv1.BackendSpecificFields = saved })
		experimentalv1.BackendSpecificFields = []experimentalv1.BackendSpecificField{{
			Path:     "spec.match.cookie",
			Backends: []string{experimentalv1.TrafficBackendGateway},
			IsSet: func(spec *experimentalv1.ExperimentSpec) bool {
				return spec.Match != nil && spec.Match.Cookie != nil
			},
		}}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "test-router-guard", Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Traffic: experimentalv1.TrafficModeSplit,
				Host:    new("guard.example.com"),
				Match:   &experimentalv1.TrafficMatch{Cookie: new("canary")},
			},
		}
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}

		err := r.reconcileSplitMode(context.Background(), exp)
		Expect(err).To(MatchError(ContainSubstring("not supported by the nginx traffic backend")))
		var cfgErr *trafficConfigError
		Expect(errors.As(err, &cfgErr)).To(BeTrue())
		getErr := k8sClient.Get(context.Background(),
			types.NamespacedName{Name: serviceNameFor(exp), Namespace: testNamespace}, &corev1.Service{})
		Expect(apierrors.IsNotFound(getErr)).To(BeTrue(), "nothing is created for a refused experiment")
	})

	It("should stop cleanup with the router's error", func() {
		ctx := context.Background()
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "test-router-error", Namespace: testNamespace},
		}
		router := &recordingRouter{err: errors.New("no parent Gateway")}
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), Router: router}

		Expect(r.cleanupResources(ctx, exp)).To(MatchError(ContainSubstring("no parent Gateway")))
		Expect(router.cleaned).To(HaveLen(1))
	})
})

var _ = Describe("Split host budget", func() {
	split := func(name, host string, enabled bool, percent int32) *experimentalv1.Experiment {
		return &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:         testBranch,
				Traffic:        experimentalv1.TrafficModeSplit,
				Host:           new(host),
				Enabled:        new(enabled),
				TrafficPercent: new(percent),
			},
		}
	}
	// routed is an experiment whose split is applied on its host.
	routed := func(host string, enabled bool, percent int32) *experimentalv1.Experiment {
		exp := split("exp-old", host, enabled, percent)
		exp.Status.Conditions = []metav1.Condition{{
			Type:               experimentalv1.ConditionTrafficRouted,
			Status:             metav1.ConditionTrue,
			Reason:             "Routed",
			LastTransitionTime: metav1.Now(),
		}}
		return exp
	}

	// refused is a split that the budget refused, so its condition is False.
	refused := func(host string, enabled bool, percent int32) *experimentalv1.Experiment {
		exp := split("exp-old", host, enabled, percent)
		exp.Status.Conditions = []metav1.Condition{{
			Type:               experimentalv1.ConditionTrafficRouted,
			Status:             metav1.ConditionFalse,
			Reason:             reasonHostBudgetExceeded,
			LastTransitionTime: metav1.Now(),
		}}
		return exp
	}

	DescribeTable("the routed split experiments on a host use its budget",
		func(router TrafficRouter, other *experimentalv1.Experiment, wantUsed int32, wantRefused bool) {
			c := fake.NewClientBuilder().WithScheme(k8sClient.Scheme()).WithObjects(other).Build()
			r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), Router: router}
			newcomer := split("exp-new", "api.example.com", true, 10)
			used, err := r.checkHostBudget(context.Background(), newcomer)
			Expect(err).NotTo(HaveOccurred())
			Expect(used).To(Equal(wantUsed))
			if wantRefused {
				Expect(used + 10).To(BeNumerically(">", DefaultHostTrafficPercent))
			} else {
				Expect(used + 10).To(BeNumerically("<=", DefaultHostTrafficPercent))
			}
		},
		Entry("routed share that fits the budget", nil, routed("api.example.com", true, 10), int32(10), false),
		Entry("routed share that takes the host over the budget under nginx", nil, routed("api.example.com", true, 15), int32(15), true),
		Entry("routed share over the budget under another router", &recordingRouter{}, routed("api.example.com", true, 15), int32(15), true),
		Entry("older split that is not routed yet holds budget", nil, split("exp-old", "api.example.com", true, 15), int32(15), true),
		Entry("split refused by the budget holds none", nil, refused("api.example.com", true, 15), int32(0), false),
		Entry("different host", &recordingRouter{}, routed("api-alt.example.com", true, 15), int32(0), false),
		Entry("same host, other disabled", &recordingRouter{}, routed("api.example.com", false, 15), int32(0), false),
	)
})
