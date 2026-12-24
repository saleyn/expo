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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// installHTTPRouteCRD installs the HTTPRoute CRD of the gateway-api module in
// go.mod, once. The suite's manager starts before it, as on a cluster without
// Gateway API.
var installHTTPRouteCRD = sync.OnceValue(func() error {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/gateway-api").Output()
	if err != nil {
		return err
	}
	path := filepath.Join(strings.TrimSpace(string(out)), "config", "crd", "standard",
		"gateway.networking.k8s.io_httproutes.yaml")
	_, err = envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{Paths: []string{path}, ErrorIfPathMissing: true})
	return err
})

func prodRef(name string, weight *int32) gatewayv1.HTTPBackendRef {
	return gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
		BackendObjectReference: gatewayv1.BackendObjectReference{
			Name: gatewayv1.ObjectName(name),
			Port: new(gatewayv1.PortNumber(8080)),
		},
		Weight: weight,
	}}
}

func pathRule(path string, refs ...gatewayv1.HTTPBackendRef) gatewayv1.HTTPRouteRule {
	return gatewayv1.HTTPRouteRule{
		Matches: []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
			Type: new(gatewayv1.PathMatchPathPrefix), Value: new(path),
		}}},
		BackendRefs: refs,
	}
}

// createRoute creates an HTTPRoute for host and returns it as the API server
// stored it, defaults included.
func createRoute(ctx context.Context, name, host string, rules ...gatewayv1.HTTPRouteRule) *gatewayv1.HTTPRoute {
	GinkgoHelper()
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname(host)},
			Rules:     rules,
		},
	}
	Expect(k8sClient.Create(ctx, route)).To(Succeed())
	DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), route) })
	return getRoute(ctx, name)
}

func getRoute(ctx context.Context, name string) *gatewayv1.HTTPRoute {
	GinkgoHelper()
	route := &gatewayv1.HTTPRoute{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: testNamespace}, route)).To(Succeed())
	return route
}

func ruleWeights(rule gatewayv1.HTTPRouteRule) []int32 {
	weights := make([]int32, 0, len(rule.BackendRefs))
	for _, ref := range rule.BackendRefs {
		weights = append(weights, weightOf(ref))
	}
	return weights
}

func splitExperiment(name, host string, percent int32) *experimentalv1.Experiment {
	return &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: experimentalv1.ExperimentSpec{
			Branch:         testBranch,
			WorkloadType:   experimentalv1.WorkloadTypeDeployment,
			Traffic:        experimentalv1.TrafficModeSplit,
			TrafficPercent: new(percent),
			Host:           new(host),
		},
	}
}

func isConfigError(err error) bool {
	var cfgErr *trafficConfigError
	return errors.As(err, &cfgErr)
}

var _ = Describe("Gateway traffic router", func() {
	var (
		ctx    context.Context
		router TrafficRouter
	)

	BeforeEach(func() {
		Expect(installHTTPRouteCRD()).To(Succeed())
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 60*time.Second)
		DeferCleanup(cancel)
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway}
		router = r.trafficRouter()
		Expect(router.Name()).To(Equal(TrafficBackendGateway))
	})

	It("should weight every rule of the production route, re-weight it, and restore it", func() {
		original := createRoute(ctx, "gw-weights", "gw-weights.example.com",
			pathRule("/api", prodRef("prod-a", nil), prodRef("prod-b", new(int32(3)))),
			pathRule("/", prodRef("prod-c", nil)),
		)
		exp := splitExperiment("experiment-dyn-gw-weights", "gw-weights.example.com", 10)
		exp.Spec.Match = &experimentalv1.TrafficMatch{
			Header: &experimentalv1.HeaderMatch{Name: "X-Canary", Value: "1"},
			Cookie: new("canary"),
		}

		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())
		route := getRoute(ctx, "gw-weights")
		Expect(route.Spec.Rules).To(HaveLen(4))
		By("giving the experiment 10% of each rule and keeping production's ratios")
		Expect(ruleWeights(route.Spec.Rules[0])).To(Equal([]int32{90, 270, 40}))
		Expect(ruleWeights(route.Spec.Rules[1])).To(Equal([]int32{90, 10}))
		Expect(string(route.Spec.Rules[0].BackendRefs[2].Name)).To(Equal(serviceNameFor(exp)))

		By("adding a match rule per weighted rule that copies its path")
		mr := route.Spec.Rules[2]
		Expect(string(*mr.Name)).To(Equal("expo-experiment-dyn-gw-weights-0"))
		Expect(mr.Matches).To(HaveLen(2))
		Expect(*mr.Matches[0].Path.Value).To(Equal("/api"))
		Expect(mr.Matches[0].Headers).To(ConsistOf(HaveField("Name", gatewayv1.HTTPHeaderName("X-Canary"))))
		Expect(mr.Matches[1].Headers[0].Value).To(Equal(`(.*;)?\s*canary=always(;.*)?`))
		Expect(ruleWeights(mr)).To(Equal([]int32{1}))
		Expect(route.Annotations).To(HaveKey(annotationSplit))

		By("re-weighting on a trafficPercent change")
		exp.Spec.TrafficPercent = new(int32(25))
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())
		route = getRoute(ctx, "gw-weights")
		Expect(ruleWeights(route.Spec.Rules[0])).To(Equal([]int32{75, 225, 100}))
		Expect(route.Spec.Rules).To(HaveLen(4))

		By("writing nothing when the spec is unchanged")
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "gw-weights").ResourceVersion).To(Equal(route.ResourceVersion))

		By("restoring the route on cleanup")
		Expect(router.CleanupSplit(ctx, exp)).To(Succeed())
		restored := getRoute(ctx, "gw-weights")
		Expect(restored.Spec).To(Equal(original.Spec))
		Expect(restored.Annotations).NotTo(HaveKey(annotationSplit))

		By("doing nothing when cleanup runs again")
		Expect(router.CleanupSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "gw-weights").ResourceVersion).To(Equal(restored.ResourceVersion))
	})

	It("should refuse a host with no route or several, and change nothing", func() {
		exp := splitExperiment("experiment-dyn-gw-lookup", "gw-lookup.example.com", 10)
		err := router.ReconcileSplit(ctx, exp)
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("no HTTPRoute in namespace default lists host gw-lookup.example.com"))

		a := createRoute(ctx, "gw-lookup-a", "gw-lookup.example.com", pathRule("/", prodRef("prod", nil)))
		b := createRoute(ctx, "gw-lookup-b", "gw-lookup.example.com", pathRule("/", prodRef("prod", nil)))
		err = router.ReconcileSplit(ctx, exp)
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("gw-lookup-a, gw-lookup-b"))
		Expect(getRoute(ctx, a.Name).ResourceVersion).To(Equal(a.ResourceVersion))
		Expect(getRoute(ctx, b.Name).ResourceVersion).To(Equal(b.ResourceVersion))
	})

	It("should keep a rule that another writer rewrote and restore the rest", func() {
		createRoute(ctx, "gw-rewrite", "gw-rewrite.example.com",
			pathRule("/api", prodRef("prod-a", nil)),
			pathRule("/", prodRef("prod-b", new(int32(2)))),
		)
		exp := splitExperiment("experiment-dyn-gw-rewrite", "gw-rewrite.example.com", 20)
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())

		route := getRoute(ctx, "gw-rewrite")
		route.Spec.Rules[0].BackendRefs = []gatewayv1.HTTPBackendRef{prodRef("prod-d", new(int32(5)))}
		Expect(k8sClient.Update(ctx, route)).To(Succeed())

		Expect(router.CleanupSplit(ctx, exp)).To(Succeed())
		route = getRoute(ctx, "gw-rewrite")
		Expect(route.Spec.Rules).To(HaveLen(2))
		Expect(string(route.Spec.Rules[0].BackendRefs[0].Name)).To(Equal("prod-d"))
		Expect(ruleWeights(route.Spec.Rules[0])).To(Equal([]int32{5}))
		Expect(ruleWeights(route.Spec.Rules[1])).To(Equal([]int32{2}))
		Expect(route.Annotations).NotTo(HaveKey(annotationSplit))
	})

	It("should refuse a route that another experiment weights, or weights it cannot express", func() {
		createRoute(ctx, "gw-taken", "gw-taken.example.com", pathRule("/", prodRef("prod", nil)))
		Expect(router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-first", "gw-taken.example.com", 10))).To(Succeed())
		err := router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-second", "gw-taken.example.com", 10))
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("already weighted for experiment experiment-dyn-gw-first"))

		heavy := createRoute(ctx, "gw-heavy", "gw-heavy.example.com", pathRule("/", prodRef("prod", new(int32(20000)))))
		err = router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-heavy", "gw-heavy.example.com", 10))
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("weights sum to 20000"))
		Expect(getRoute(ctx, heavy.Name).ResourceVersion).To(Equal(heavy.ResourceVersion))
	})

	It("should restore the old route when the host changes", func() {
		oldRoute := createRoute(ctx, "gw-move-old", "gw-move-old.example.com", pathRule("/", prodRef("prod", nil)))
		createRoute(ctx, "gw-move-new", "gw-move-new.example.com", pathRule("/", prodRef("prod", nil)))
		exp := splitExperiment("experiment-dyn-gw-move", "gw-move-old.example.com", 10)
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())

		exp.Spec.Host = new("gw-move-new.example.com")
		Expect(router.ReconcileSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "gw-move-old").Spec).To(Equal(oldRoute.Spec))
		Expect(ruleWeights(getRoute(ctx, "gw-move-new").Spec.Rules[0])).To(Equal([]int32{90, 10}))
	})

	It("should report a missing route as TrafficRouted=False and leave other routes alone", func() {
		other := createRoute(ctx, "gw-status-other", "gw-status-other.example.com", pathRule("/", prodRef("prod", nil)))

		// Stored in none mode, so the suite's nginx manager never routes it.
		key := types.NamespacedName{Name: "experiment-dyn-gw-status", Namespace: testNamespace}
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
		exp.Spec.Host = new("gw-status.example.com")

		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway}
		Expect(r.reconcileResources(ctx, exp, nil)).NotTo(Succeed())
		cond := metaFindCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("TrafficConfigError"))
		Expect(cond.Message).To(ContainSubstring("gw-status.example.com"))
		Expect(getRoute(ctx, other.Name).ResourceVersion).To(Equal(other.ResourceVersion))
	})
})

func metaFindCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

func TestApplySplitEdgeWeights(t *testing.T) {
	for _, tc := range []struct {
		percent int32
		want    []int32
	}{
		{0, []int32{100, 0}},
		{100, []int32{0, 100}},
	} {
		route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{
			Rules: []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
		}}
		exp := splitExperiment("experiment-dyn-edge", "edge.example.com", tc.percent)
		if err := applySplit(route, exp); err != nil {
			t.Fatalf("percent %d: %v", tc.percent, err)
		}
		if got := ruleWeights(route.Spec.Rules[0]); !slices.Equal(got, tc.want) {
			t.Fatalf("percent %d: weights %v, want %v", tc.percent, got, tc.want)
		}
		stripSplit(route, exp)
		if got := route.Spec.Rules[0].BackendRefs; len(got) != 1 || got[0].Weight != nil {
			t.Fatalf("percent %d: strip must restore the unset weight, got %+v", tc.percent, got)
		}
	}
}

func TestApplySplitLimits(t *testing.T) {
	exp := splitExperiment("experiment-dyn-limits", "limits.example.com", 10)
	exp.Spec.Match = &experimentalv1.TrafficMatch{Header: &experimentalv1.HeaderMatch{Name: "X-Canary", Value: "1"}}

	rules := make([]gatewayv1.HTTPRouteRule, 0, 9)
	for range 9 {
		rules = append(rules, pathRule("/", prodRef("prod", nil)))
	}
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: rules}}
	if err := applySplit(route, exp); err == nil || !strings.Contains(err.Error(), "would need 18 rules") {
		t.Fatalf("9 rules plus 9 match rules must be refused, got %v", err)
	}

	redirect := gatewayv1.HTTPRouteRule{Filters: []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect}}}
	route = &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{redirect}}}
	if err := applySplit(route, exp); err == nil || !strings.Contains(err.Error(), "no rule with backends") {
		t.Fatalf("a route of redirects has nothing to weight, got %v", err)
	}
}

func TestExperimentsForRoute(t *testing.T) {
	s := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	splitOn := splitExperiment("experiment-dyn-on-host", "map.example.com", 10)
	otherHost := splitExperiment("experiment-dyn-other-host", "other.example.com", 10)
	notSplit := splitExperiment("experiment-dyn-not-split", "map.example.com", 10)
	notSplit.Spec.Traffic = experimentalv1.TrafficModeNone
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(splitOn, otherHost, notSplit).Build()
	r := &ExperimentReconciler{Client: c}

	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{
			Name: "map", Namespace: testNamespace,
			Annotations: map[string]string{annotationSplit: `{"experiment":"experiment-dyn-recorded","weights":[]}`},
		},
		Spec: gatewayv1.HTTPRouteSpec{Hostnames: []gatewayv1.Hostname{"map.example.com"}},
	}
	requests := r.experimentsForRoute(context.Background(), route)
	got := make([]string, 0, len(requests))
	for _, req := range requests {
		got = append(got, req.Name)
	}
	want := []string{"experiment-dyn-on-host", "experiment-dyn-recorded"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// TestDocumentedSplitExampleOnBothBackends reads the backend example from
// docs/api.md and checks that the same experiment gives the documented result on
// each backend: a 10% canary weight on nginx, and 90/10 weights on the
// production route on gateway.
func TestDocumentedSplitExampleOnBothBackends(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "api.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(doc), "Example: the experiment below runs unchanged on either backend.")
	if !ok {
		t.Fatal("docs/api.md no longer has the traffic backend example")
	}
	_, rest, _ = strings.Cut(rest, "```yaml\n")
	block, _, _ := strings.Cut(rest, "```")

	exp := &experimentalv1.Experiment{}
	if err := yaml.UnmarshalStrict([]byte(block), exp); err != nil {
		t.Fatalf("documented example does not decode: %v", err)
	}

	if got := canaryAnnotations(exp.Spec.Match, *exp.Spec.TrafficPercent)[annotationCanaryWeight]; got != "10" {
		t.Fatalf("nginx canary weight = %q, documented as 10", got)
	}
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{
		Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname(*exp.Spec.Host)},
		Rules:     []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("checkout", nil))},
	}}
	if err := applySplit(route, exp); err != nil {
		t.Fatal(err)
	}
	refs := route.Spec.Rules[0].BackendRefs
	if got := ruleWeights(route.Spec.Rules[0]); !slices.Equal(got, []int32{90, 10}) ||
		string(refs[1].Name) != "experiment-dyn-checkout-v2-svc" {
		t.Fatalf("gateway weights %v to %s, documented as 90 and 10 to experiment-dyn-checkout-v2-svc", got, refs[1].Name)
	}
}

var _ = Describe("Gateway traffic router after an experiment is deleted", func() {
	It("should restore the production route when the Experiment no longer exists", func() {
		Expect(installHTTPRouteCRD()).To(Succeed())
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		original := createRoute(ctx, "gw-deleted", "gw-deleted.example.com", pathRule("/", prodRef("prod", nil)))
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway}
		exp := splitExperiment("experiment-dyn-gw-deleted", "gw-deleted.example.com", 30)
		Expect(r.trafficRouter().ReconcileSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "gw-deleted").Spec).NotTo(Equal(original.Spec))

		// The experiment was never stored, so Reconcile finds it gone, as after a
		// deletion that owner references alone cannot clean up.
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{
			Name: exp.Name, Namespace: exp.Namespace,
		}})
		Expect(err).NotTo(HaveOccurred())
		restored := getRoute(ctx, "gw-deleted")
		Expect(restored.Spec).To(Equal(original.Spec))
		Expect(restored.Annotations).NotTo(HaveKey(annotationSplit))
	})
})
