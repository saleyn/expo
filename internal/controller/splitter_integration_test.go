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
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// The specs run against the manager of the suite, so they also check that the
// watches bring each experiment to its state without a change to its spec.
var _ = Describe("Shared canary host", func() {
	const (
		host    = "shared-host.example.com"
		timeout = 20 * time.Second
		poll    = 100 * time.Millisecond
	)

	create := func(ctx context.Context, name string, percent int32) *experimentalv1.Experiment {
		GinkgoHelper()
		exp := splitExperiment(name, host, percent)
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		DeferCleanup(func(ctx context.Context) {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, exp))).To(Succeed())
			Eventually(func() error {
				return k8sClient.Get(ctx, client.ObjectKeyFromObject(exp), &experimentalv1.Experiment{})
			}, timeout, poll).ShouldNot(Succeed())
		})
		markWorkloadReady(ctx, k8sClient, client.ObjectKeyFromObject(exp))
		return exp
	}
	reason := func(ctx context.Context, exp *experimentalv1.Experiment) func() string {
		return func() string {
			got := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(exp), got); err != nil {
				return err.Error()
			}
			return trafficCondition(got).Reason
		}
	}
	// canary returns the name, weight and backend of each canary Ingress.
	canary := func(ctx context.Context) func() []string {
		return func() []string {
			list := &networkingv1.IngressList{}
			if err := k8sClient.List(ctx, list, client.InNamespace(testNamespace)); err != nil {
				return []string{err.Error()}
			}
			var out []string
			for _, ing := range list.Items {
				if ing.Annotations[annotationCanary] == labelValueTrue && ing.Spec.Rules[0].Host == host {
					out = append(out, ing.Name, ing.Annotations[annotationCanaryWeight],
						ing.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name)
				}
			}
			return out
		}
	}

	It("should split a host between two experiments with one splitter, and refuse a third over the budget", func(ctx SpecContext) {
		createProductionIngress(ctx, host)
		splitter := client.ObjectKey{Name: splitterNameFor(host), Namespace: testNamespace}

		first := create(ctx, "experiment-dyn-shared-first", 5)
		Eventually(reason(ctx, first), timeout, poll).Should(Equal(trafficReady))
		Expect(canary(ctx)()).To(Equal([]string{ingressNameFor(first), "5", serviceNameFor(first)}))

		second := create(ctx, "experiment-dyn-shared-second", 10)
		Eventually(reason(ctx, second), timeout, poll).Should(Equal(reasonSplitterNotReady))
		Expect(canary(ctx)()).To(Equal([]string{ingressNameFor(first), "5", serviceNameFor(first)}))

		markWorkloadReady(ctx, k8sClient, splitter)
		Eventually(reason(ctx, second), timeout, poll).Should(Equal(trafficReady))
		Eventually(reason(ctx, first), timeout, poll).Should(Equal(trafficReady))
		Expect(canary(ctx)()).To(Equal([]string{splitter.Name, "15", splitter.Name}))

		config := &corev1.ConfigMap{}
		Expect(k8sClient.Get(ctx, splitter, config)).To(Succeed())
		for _, exp := range []*experimentalv1.Experiment{first, second} {
			svc := &corev1.Service{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: serviceNameFor(exp), Namespace: testNamespace}, svc)).To(Succeed())
			Expect(config.Data[splitterConfigKey]).To(ContainSubstring("server " + svc.Spec.ClusterIP + ":80;"))
		}

		third := create(ctx, "experiment-dyn-shared-third", 10)
		Eventually(reason(ctx, third), timeout, poll).Should(Equal(reasonHostBudgetExceeded))
		Eventually(func(g Gomega) {
			events := &eventsv1.EventList{}
			g.Expect(k8sClient.List(ctx, events, client.InNamespace(testNamespace))).To(Succeed())
			g.Expect(events.Items).To(ContainElement(And(
				HaveField("Regarding.Name", third.Name),
				HaveField("Type", corev1.EventTypeWarning),
				HaveField("Reason", reasonHostBudgetExceeded),
				HaveField("Note", ContainSubstring("15% of its 20% traffic budget")),
			)))
		}, timeout, poll).Should(Succeed())
		Expect(canary(ctx)()).To(Equal([]string{splitter.Name, "15", splitter.Name}))

		// The first one's share is free once it is gone, so the third starts.
		// The second was alone for a moment, so the splitter is a new one.
		Expect(k8sClient.Delete(ctx, first)).To(Succeed())
		Eventually(reason(ctx, third), timeout, poll).Should(Equal(reasonSplitterNotReady))
		markWorkloadReady(ctx, k8sClient, splitter)
		Eventually(reason(ctx, third), timeout, poll).Should(Equal(trafficReady))
		Eventually(canary(ctx), timeout, poll).Should(Equal([]string{splitter.Name, "20", splitter.Name}))

		Expect(k8sClient.Delete(ctx, third)).To(Succeed())
		Eventually(canary(ctx), timeout, poll).Should(Equal([]string{ingressNameFor(second), "10", serviceNameFor(second)}))
		Eventually(func() error {
			return k8sClient.Get(ctx, splitter, &appsv1.Deployment{})
		}, timeout, poll).ShouldNot(Succeed())
	})
})
