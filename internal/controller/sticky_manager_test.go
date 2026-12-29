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
	"path/filepath"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// This spec runs its own API server, since the suite's manager uses the nginx
// backend and would reconcile the same Experiments.
var _ = Describe("Sticky split under a gateway manager", func() {
	It("should follow the route's annotation, keep its buckets, and refuse a split by request", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		routeCRD, err := httpRouteCRDPath()
		Expect(err).NotTo(HaveOccurred())
		env := &envtest.Environment{
			CRDDirectoryPaths: []string{filepath.Join("..", "..", configVolumeName, "crd", "bases"), routeCRD,
				filepath.Join(filepath.Dir(routeCRD), "gateway.networking.k8s.io_gateways.yaml")},
			ErrorIfCRDPathMissing: true,
			BinaryAssetsDirectory: getFirstFoundEnvTestBinaryDir(),
		}
		restConfig, err := env.Start()
		Expect(err).NotTo(HaveOccurred())
		c, err := client.New(restConfig, client.Options{Scheme: clientgoscheme.Scheme})
		Expect(err).NotTo(HaveOccurred())

		// startManager runs a new controller and returns the function that stops
		// it and waits for its end.
		startManager := func() func() {
			GinkgoHelper()
			mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
				Scheme:     clientgoscheme.Scheme,
				Cache:      CacheOptions(),
				Metrics:    metricsserver.Options{BindAddress: "0"},
				Controller: config.Controller{SkipNameValidation: new(true)},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect((&ExperimentReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader(),
				TrafficBackend: TrafficBackendGateway}).SetupWithManager(mgr)).To(Succeed())
			mgrCtx, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- mgr.Start(mgrCtx) }()
			return func() {
				GinkgoHelper()
				stop()
				Eventually(done, 30*time.Second).Should(Receive(Succeed()))
			}
		}
		stopManager := startManager()
		DeferCleanup(func() {
			stopManager()
			Expect(env.Stop()).To(Succeed())
		})

		Expect(ensureProgrammedGateway(ctx, c)).To(Succeed())
		route := prodRoute(statusRoute, statusHost, "")
		parents := route.Status.Parents
		Expect(c.Create(ctx, route)).To(Succeed())
		parents[0].ControllerName = testGatewayController
		parents[0].Conditions[0].Reason, parents[0].Conditions[0].LastTransitionTime = testReason, metav1.Now()
		route.Status.Parents = parents
		Expect(c.Status().Update(ctx, route)).To(Succeed())

		const timeout, poll = 30 * time.Second, 50 * time.Millisecond
		getExp := func(name string) *experimentalv1.Experiment {
			exp := &experimentalv1.Experiment{}
			Expect(c.Get(ctx, client.ObjectKey{Name: name, Namespace: testNamespace}, exp)).To(Succeed())
			return exp
		}
		condition := func(name string) func() metav1.Condition {
			return func() metav1.Condition {
				if cond := meta.FindStatusCondition(getExp(name).Status.Conditions,
					experimentalv1.ConditionTrafficRouted); cond != nil {
					return *cond
				}
				return metav1.Condition{}
			}
		}
		// served returns the buckets that the route sends to splitA.
		served := func() []int32 {
			got := &gatewayv1.HTTPRoute{}
			Expect(c.Get(ctx, client.ObjectKeyFromObject(route), got)).To(Succeed())
			return bucketsServed(got, "/")[splitA+"-svc"]
		}
		reportPods := func(name string, ready int32) {
			GinkgoHelper()
			Eventually(func() error {
				dep := &appsv1.Deployment{}
				if err := c.Get(ctx, client.ObjectKey{Name: name, Namespace: testNamespace}, dep); err != nil {
					return err
				}
				dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation,
					Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: ready}
				return c.Status().Update(ctx, dep)
			}, timeout, poll).Should(Succeed())
		}
		annotate := func(value string) {
			GinkgoHelper()
			patch := client.RawPatch("application/merge-patch+json",
				[]byte(`{"metadata":{"annotations":{"`+annotationEdgeBuckets+`":`+value+`}}}`))
			Expect(c.Patch(ctx, route.DeepCopy(), patch)).To(Succeed())
		}

		By("refusing a route without the annotation, and changing nothing")
		Expect(c.Create(ctx, stickyExperiment(splitA, 5))).To(Succeed())
		reportPods(splitA, 1)
		Eventually(condition(splitA), timeout, poll).Should(And(HaveField("Reason", reasonTrafficConfigError),
			HaveField("Message", And(ContainSubstring(statusRoute), ContainSubstring(annotationEdgeBuckets)))))
		unchanged := &gatewayv1.HTTPRoute{}
		Expect(c.Get(ctx, client.ObjectKeyFromObject(route), unchanged)).To(Succeed())
		Expect(unchanged.Spec.Rules).To(HaveLen(1))

		By("routing it once the annotation is added, without a change to the Experiment")
		annotate(`"true"`)
		Eventually(condition(splitA), timeout, poll).Should(HaveField("Reason", trafficReady))
		buckets := getExp(splitA).Status.Buckets
		Expect(buckets).To(HaveLen(5))
		sorted := slices.Sorted(slices.Values(buckets))
		Expect(served()).To(Equal(sorted))

		By("withdrawing the bucket rules when the annotation is removed")
		annotate("null")
		Eventually(served, timeout, poll).Should(BeEmpty())
		annotate(`"true"`)
		Eventually(served, timeout, poll).Should(Equal(sorted))

		By("keeping the buckets while no pod is ready")
		reportPods(splitA, 0)
		Eventually(served, timeout, poll).Should(BeEmpty())
		Eventually(condition(splitA), timeout, poll).Should(HaveField("Reason", reasonWorkloadNotReady))
		Expect(getExp(splitA).Status.Buckets).To(Equal(buckets))

		By("returning the same users after a restart of the controller")
		stopManager()
		reportPods(splitA, 1)
		stopManager = startManager()
		Eventually(served, timeout, poll).Should(Equal(sorted))
		Eventually(condition(splitA), timeout, poll).Should(HaveField("Reason", trafficReady))
		Expect(getExp(splitA).Status.Buckets).To(Equal(buckets))

		By("refusing a split by request on the host, and taking it without a percentage")
		byRequest := splitExperiment(splitB, statusHost, 5)
		Expect(c.Create(ctx, byRequest)).To(Succeed())
		reportPods(splitB, 1)
		Eventually(condition(splitB), timeout, poll).Should(And(HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", reasonSplitByConflict), HaveField("Message", ContainSubstring(splitA))))
		Expect(getExp(splitB).Spec.SplitBy).To(Equal(experimentalv1.SplitByRequest), "the API server's default")
		Expect(served()).To(Equal(sorted))
		Expect(c.Patch(ctx, byRequest, client.RawPatch("application/merge-patch+json",
			[]byte(`{"spec":{"trafficPercent":0,"match":{"cookie":"beta"}}}`)))).To(Succeed())
		Eventually(condition(splitB), timeout, poll).Should(HaveField("Reason", trafficReady))
		Expect(served()).To(Equal(sorted))
	})
})
