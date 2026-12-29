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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

// httpRouteCRDPath returns the HTTPRoute CRD file of the gateway-api module in
// go.mod.
func httpRouteCRDPath() (string, error) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/gateway-api").Output()
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(string(out)), "config", "crd", "standard",
		"gateway.networking.k8s.io_httproutes.yaml"), nil
}

// installHTTPRouteCRD installs the HTTPRoute CRD of the gateway-api module in
// go.mod, once. The suite's manager starts before it, as on a cluster without
// Gateway API.
var installHTTPRouteCRD = sync.OnceValue(func() error {
	path, err := httpRouteCRDPath()
	if err != nil {
		return err
	}
	// The Gateway CRD sits beside the HTTPRoute one; the manager watches both.
	gateways := filepath.Join(filepath.Dir(path), "gateway.networking.k8s.io_gateways.yaml")
	_, err = envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{
		Paths: []string{path, gateways}, ErrorIfPathMissing: true,
	})
	if err != nil {
		return err
	}
	// Routes that the specs accept name the test Gateway, which must exist and
	// be Programmed for them to carry weights.
	return ensureProgrammedGateway(context.Background(), k8sClient)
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

const (
	testGatewayController = "example.com/gateway-controller"
	testReason            = "Test"
)

// testGateway is the parent Gateway of the routes the tests create.
const testGateway = "shared-gw"

func testParentRefs() gatewayv1.CommonRouteSpec {
	return gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{Name: testGateway}}}
}

// setAccepted writes the Accepted condition of the route's first parent, as a
// Gateway controller does.
func setAccepted(ctx context.Context, name string, status metav1.ConditionStatus) {
	GinkgoHelper()
	route := getRoute(ctx, name)
	route.Status.Parents = []gatewayv1.RouteParentStatus{{
		ParentRef:      route.Spec.ParentRefs[0],
		ControllerName: testGatewayController,
		Conditions: []metav1.Condition{{
			Type:               string(gatewayv1.RouteConditionAccepted),
			Status:             status,
			Reason:             testReason,
			LastTransitionTime: metav1.Now(),
		}},
	}}
	Expect(k8sClient.Status().Update(ctx, route)).To(Succeed())
}

// createRoute creates an HTTPRoute for host that its parent accepts, and
// returns it as the API server stored it, defaults included.
func createRoute(ctx context.Context, name, host string, rules ...gatewayv1.HTTPRouteRule) *gatewayv1.HTTPRoute {
	GinkgoHelper()
	createPendingRoute(ctx, name, host, rules...)
	setAccepted(ctx, name, metav1.ConditionTrue)
	return getRoute(ctx, name)
}

// createPendingRoute creates an HTTPRoute for host that no Gateway controller
// has reported on yet.
func createPendingRoute(ctx context.Context, name, host string, rules ...gatewayv1.HTTPRouteRule) {
	GinkgoHelper()
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: testParentRefs(),
			Hostnames:       []gatewayv1.Hostname{gatewayv1.Hostname(host)},
			Rules:           rules,
		},
	}
	Expect(k8sClient.Create(ctx, route)).To(Succeed())
	DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), route) })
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
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway,
			podsReady: podsAlwaysReady}
		router = r.trafficRouter()
		Expect(router.Name()).To(Equal(TrafficBackendGateway))
	})

	It("should weight every rule of the production route, re-weight it, and restore it", func() {
		// A timeout on one rule keeps the match rules from being merged.
		api := pathRule("/api", prodRef("prod-a", nil), prodRef("prod-b", new(int32(3))))
		api.Timeouts = &gatewayv1.HTTPRouteTimeouts{Request: new(gatewayv1.Duration("5s"))}
		original := createRoute(ctx, "gw-weights", "gw-weights.example.com",
			api,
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

	It("should refuse a route that an earlier release weighted for another experiment, or weights it cannot express", func() {
		createRoute(ctx, "gw-taken", "gw-taken.example.com", pathRule("/", prodRef("prod", nil)))
		Expect(router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-first", "gw-taken.example.com", 10))).To(Succeed())
		// A record of an earlier release does not say what share its experiment has.
		taken := getRoute(ctx, "gw-taken")
		rec := readSplitRecord(taken)
		rec.Splits = nil
		data, err := json.Marshal(rec)
		Expect(err).NotTo(HaveOccurred())
		taken.Annotations[annotationSplit] = string(data)
		Expect(k8sClient.Update(ctx, taken)).To(Succeed())
		err = router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-second", "gw-taken.example.com", 10))
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("already weighted for experiment experiment-dyn-gw-first"))

		heavy := createRoute(ctx, "gw-heavy", "gw-heavy.example.com", pathRule("/", prodRef("prod", new(int32(20000)))))
		err = router.ReconcileSplit(ctx, splitExperiment("experiment-dyn-gw-heavy", "gw-heavy.example.com", 10))
		Expect(isConfigError(err)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("weights sum to 20000"))
		Expect(getRoute(ctx, heavy.Name).ResourceVersion).To(Equal(heavy.ResourceVersion))
	})

	It("should take one experiment off a shared route and leave the other", func() {
		platform := createRoute(ctx, "gw-shared", "gw-shared.example.com",
			pathRule("/api", prodRef("prod-a", new(int32(3))), prodRef("prod-b", new(int32(1)))),
			pathRule("/", prodRef("prod-a", nil)))
		first := splitExperiment("experiment-dyn-gw-one", "gw-shared.example.com", 5)
		second := splitExperiment("experiment-dyn-gw-two", "gw-shared.example.com", 10)
		route := getRoute(ctx, "gw-shared")
		Expect(applySplit(route, first)).To(Succeed())
		Expect(applySplit(route, second)).To(Succeed())
		Expect(k8sClient.Update(ctx, route)).To(Succeed())
		route = getRoute(ctx, "gw-shared")
		Expect(ruleWeights(route.Spec.Rules[0])).To(Equal([]int32{255, 85, 20, 40}))
		Expect(ruleWeights(route.Spec.Rules[1])).To(Equal([]int32{85, 5, 10}))

		Expect(router.CleanupSplit(ctx, first)).To(Succeed())
		route = getRoute(ctx, "gw-shared")
		Expect(ruleWeights(route.Spec.Rules[0])).To(Equal([]int32{270, 90, 40}))
		Expect(ruleWeights(route.Spec.Rules[1])).To(Equal([]int32{90, 10}))
		Expect(readSplitRecord(route).experiments()).To(Equal([]string{second.Name}))

		Expect(router.CleanupSplit(ctx, second)).To(Succeed())
		route = getRoute(ctx, "gw-shared")
		Expect(route.Spec).To(Equal(platform.Spec))
		Expect(route.Annotations).NotTo(HaveKey(annotationSplit))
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

		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway,
			podsReady: podsAlwaysReady}
		Expect(r.reconcileResources(ctx, exp, nil)).NotTo(Succeed())
		cond := metaFindCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("NoMatchingRoute"))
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
	for i := range 9 {
		// Different timeouts keep the match rules from being merged.
		rule := pathRule("/", prodRef("prod", nil))
		rule.Timeouts = &gatewayv1.HTTPRouteTimeouts{Request: new(gatewayv1.Duration(fmt.Sprintf("%ds", i+1)))}
		rules = append(rules, rule)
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
	_, rest, ok := strings.Cut(string(doc), "Example: the experiment file below runs unchanged on either backend.")
	if !ok {
		t.Fatal("docs/api.md no longer has the traffic backend example")
	}
	_, rest, _ = strings.Cut(rest, "```yaml\n")
	block, _, _ := strings.Cut(rest, "```")

	// The example is an experiment file: spec keys at the top level, plus the
	// namespace. expo names it experiment-dyn-checkout-v2 after the branch, as
	// the CLI tests check.
	file := struct {
		Namespace string `json:"namespace"`
		experimentalv1.ExperimentSpec
	}{}
	if err := yaml.UnmarshalStrict([]byte(block), &file); err != nil {
		t.Fatalf("documented example does not decode: %v", err)
	}
	exp := &experimentalv1.Experiment{Spec: file.ExperimentSpec}
	exp.Name, exp.Namespace = "experiment-dyn-checkout-v2", file.Namespace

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
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway,
			podsReady: podsAlwaysReady}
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

// TestGroupTagSetsOnlySelectedBranch checks that a grouped experiment's edge
// rules set the group tag on the experiment's own backend refs, the weighted
// one and the match-rule one, and never on a production ref. A request the edge
// does not select reaches production with no tag.
func TestGroupTagSetsOnlySelectedBranch(t *testing.T) {
	group := "checkout-v2"
	exp := splitExperiment("experiment-dyn-tag", "tag.example.com", 10)
	exp.Spec.ExperimentGroup = new(group)
	exp.Spec.Match = &experimentalv1.TrafficMatch{
		Header: &experimentalv1.HeaderMatch{Name: "X-Group-Pin", Value: "yes"},
	}
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{
		Rules: []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
	}}
	if err := applySplit(route, exp); err != nil {
		t.Fatalf("applySplit: %v", err)
	}

	service := serviceNameFor(exp)
	for i, rule := range route.Spec.Rules {
		for _, ref := range rule.BackendRefs {
			isExperiment := string(ref.Name) == service
			if !isExperiment {
				// A production ref only removes the tag, never sets it.
				if len(ref.Filters) != 1 || !isRefStripFilter(ref.Filters[0]) {
					t.Fatalf("rule %d: production ref %s must carry only the tag strip, got %+v",
						i, ref.Name, ref.Filters)
				}
				continue
			}
			if len(ref.Filters) != 1 {
				t.Fatalf("rule %d: experiment ref must carry one tag filter, got %d", i, len(ref.Filters))
			}
			f := ref.Filters[0]
			if f.Type != gatewayv1.HTTPRouteFilterRequestHeaderModifier || f.RequestHeaderModifier == nil {
				t.Fatalf("rule %d: tag filter type %q, want RequestHeaderModifier", i, f.Type)
			}
			want := []gatewayv1.HTTPHeader{
				{Name: groupHeader, Value: group},
				{Name: groupBaggage, Value: groupBaggageKey + "=" + group},
			}
			m := f.RequestHeaderModifier
			if !reflect.DeepEqual(m.Set, want) || len(m.Add) != 0 || len(m.Remove) != 0 {
				t.Fatalf("rule %d: tag filter = %+v, want set %+v only", i, m, want)
			}
		}
	}

	// The weighted rule and the match rule each carry one experiment ref.
	tagged := 0
	for _, rule := range route.Spec.Rules {
		for _, ref := range rule.BackendRefs {
			if len(ref.Filters) > 0 && !isRefStripFilter(ref.Filters[0]) {
				tagged++
			}
		}
	}
	if tagged != 2 {
		t.Fatalf("tagged experiment refs = %d, want 2 (weighted rule and match rule)", tagged)
	}
}

// testEdgeRoute names the edge route in the strip tests.
const testEdgeRoute = "edge-route"

// stripRule is a production rule whose filters remove the inbound tag, as the
// platform writes it on an edge route. other adds header changes beside it.
func stripRule(path, service string, other bool) gatewayv1.HTTPRouteRule {
	rule := pathRule(path, prodRef(service, nil))
	m := &gatewayv1.HTTPHeaderFilter{Remove: []string{groupHeader, groupBaggage}}
	if other {
		m.Remove = append(m.Remove, "x-internal")
		m.Set = []gatewayv1.HTTPHeader{{Name: "x-edge", Value: "1"}}
	}
	rule.Filters = []gatewayv1.HTTPRouteFilter{{
		Type:                  gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: m,
	}}
	return rule
}

// TestGroupedSplitMovesEdgeStrip checks that a grouped split moves the tag
// strip of each weighted rule onto the production refs, keeps the rule's other
// header changes, passes the edge check again after a restore, and that
// cleanup gives back the platform's route unchanged.
func TestGroupedSplitMovesEdgeStrip(t *testing.T) {
	exp := splitExperiment("experiment-dyn-move", "move.example.com", 20)
	exp.Spec.ExperimentGroup = new("move")
	for _, other := range []bool{false, true} {
		route := &gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{Name: testEdgeRoute,
				Annotations: map[string]string{annotationTagRole: tagRoleEdge}},
			Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{stripRule("/", "prod", other)}},
		}
		original := route.DeepCopy()
		if err := checkEdgeRoute(route); err != nil {
			t.Fatalf("other=%v: platform route fails the edge check: %v", other, err)
		}
		if err := applySplit(route, exp); err != nil {
			t.Fatalf("other=%v: applySplit: %v", other, err)
		}
		rule := route.Spec.Rules[0]
		if stripsTag(rule) {
			t.Fatalf("other=%v: the rule still strips the tag, which would remove the variant's tag", other)
		}
		if other {
			m := rule.Filters[0].RequestHeaderModifier
			if !slices.Equal(m.Remove, []string{"x-internal"}) || len(m.Set) != 1 {
				t.Fatalf("other=%v: rule header filter = %+v, want its other changes kept", other, m)
			}
		} else if len(rule.Filters) != 0 {
			t.Fatalf("other=%v: rule filters = %+v, want none", other, rule.Filters)
		}
		if len(rule.BackendRefs[0].Filters) != 1 || !isRefStripFilter(rule.BackendRefs[0].Filters[0]) {
			t.Fatalf("other=%v: production ref filters = %+v, want the tag strip", other, rule.BackendRefs[0].Filters)
		}

		// A later reconcile restores, checks and applies again, and gets the
		// same route.
		applied := route.DeepCopy()
		stripSplit(route, exp)
		if err := checkEdgeRoute(route); err != nil {
			t.Fatalf("other=%v: restored route fails the edge check: %v", other, err)
		}
		if !reflect.DeepEqual(route.Spec, original.Spec) {
			t.Fatalf("other=%v: restored spec = %+v, want %+v", other, route.Spec, original.Spec)
		}
		if err := applySplit(route, exp); err != nil {
			t.Fatalf("other=%v: second applySplit: %v", other, err)
		}
		if !reflect.DeepEqual(route.Spec, applied.Spec) {
			t.Fatalf("other=%v: second apply differs from the first", other)
		}
		stripSplit(route, exp)
		if !reflect.DeepEqual(route.Spec, original.Spec) || len(route.Annotations) != 1 {
			t.Fatalf("other=%v: cleanup left %+v %v", other, route.Spec, route.Annotations)
		}
	}
}

// TestGroupedSplitRejectsRefHeaderFilter checks that a production ref with its
// own header filter is a configuration error, since the tag strip goes there.
func TestGroupedSplitRejectsRefHeaderFilter(t *testing.T) {
	exp := splitExperiment("experiment-dyn-refmod", "refmod.example.com", 20)
	exp.Spec.ExperimentGroup = new("refmod")
	rule := stripRule("/", "prod", false)
	rule.BackendRefs[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Set: []gatewayv1.HTTPHeader{{Name: "x-backend", Value: "1"}},
		},
	}}
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: testEdgeRoute},
		Spec:       gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{rule}},
	}
	err := applySplit(route, exp)
	if !isConfigError(err) || !strings.Contains(err.Error(), "own RequestHeaderModifier") {
		t.Fatalf("applySplit: err = %v, want a configuration error about the ref's filter", err)
	}
}

// TestUngroupedSplitLeavesRefStrips checks that an ungrouped experiment never
// moves a strip, even when the platform strips on the production refs itself.
func TestUngroupedSplitLeavesRefStrips(t *testing.T) {
	exp := splitExperiment("experiment-dyn-plain", "plain.example.com", 20)
	rule := pathRule("/", prodRef("prod", nil))
	rule.BackendRefs[0].Filters = []gatewayv1.HTTPRouteFilter{refStripFilter()}
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: testEdgeRoute},
		Spec:       gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{rule}},
	}
	original := route.DeepCopy()
	if err := applySplit(route, exp); err != nil {
		t.Fatalf("applySplit: %v", err)
	}
	stripSplit(route, exp)
	if !reflect.DeepEqual(route.Spec, original.Spec) {
		t.Fatalf("spec after cleanup = %+v, want %+v", route.Spec, original.Spec)
	}
}

// TestUngroupedExperimentSetsNoTag checks that an experiment without a group
// keeps today's refs, with no filter on any backend.
func TestUngroupedExperimentSetsNoTag(t *testing.T) {
	exp := splitExperiment("experiment-dyn-plain", "plain.example.com", 10)
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{
		Rules: []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
	}}
	if err := applySplit(route, exp); err != nil {
		t.Fatalf("applySplit: %v", err)
	}
	for i, rule := range route.Spec.Rules {
		for _, ref := range rule.BackendRefs {
			if len(ref.Filters) != 0 {
				t.Fatalf("rule %d: ungrouped ref %s has filters %+v", i, ref.Name, ref.Filters)
			}
		}
	}
}

// TestGroupedSplitNeedsEdgeIsolation checks that a grouped experiment is a
// configuration error while the manager runs without
// --group-edge-isolation. The check returns before any API call, so the
// reconciler needs no client, and its zero value is the flag-off default.
func TestGroupedSplitNeedsEdgeIsolation(t *testing.T) {
	exp := splitExperiment("experiment-dyn-flag", "flag.example.com", 10)
	exp.Spec.ExperimentGroup = new("checkout-v2")
	err := (&gatewayRouter{r: &ExperimentReconciler{}}).ReconcileSplit(context.Background(), exp)
	if !isConfigError(err) || !strings.Contains(err.Error(), "--group-edge-isolation") {
		t.Fatalf("ReconcileSplit with flag off: err = %v, want a configuration error naming the flag", err)
	}
}

// TestCheckEdgeRoute checks the verify-only edge rule: the route needs the
// edge annotation, and every rule must remove both the promoted header and the
// baggage header.
func TestCheckEdgeRoute(t *testing.T) {
	strip := gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Remove: []string{groupHeader, groupBaggage},
		},
	}
	stripped := func() gatewayv1.HTTPRouteRule {
		rule := pathRule("/", prodRef("prod", nil))
		rule.Filters = []gatewayv1.HTTPRouteFilter{strip}
		return rule
	}
	partial := pathRule("/other", prodRef("prod", nil))
	partial.Filters = []gatewayv1.HTTPRouteFilter{{
		Type:                  gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Remove: []string{groupHeader}},
	}}
	edge := map[string]string{annotationTagRole: tagRoleEdge}

	cases := []struct {
		name        string
		annotations map[string]string
		rules       []gatewayv1.HTTPRouteRule
		wantErr     string
	}{
		{"no edge annotation", nil, []gatewayv1.HTTPRouteRule{stripped()}, annotationTagRole},
		{"internal role is not an edge", map[string]string{annotationTagRole: "internal"},
			[]gatewayv1.HTTPRouteRule{stripped()}, annotationTagRole},
		{"one rule lacks the strip", edge,
			[]gatewayv1.HTTPRouteRule{stripped(), partial}, "rule 1 does not remove"},
		{"strip on every rule", edge,
			[]gatewayv1.HTTPRouteRule{stripped(), stripped()}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := &gatewayv1.HTTPRoute{
				ObjectMeta: metav1.ObjectMeta{Name: testEdgeRoute, Annotations: tc.annotations},
				Spec:       gatewayv1.HTTPRouteSpec{Rules: tc.rules},
			}
			err := checkEdgeRoute(route)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkEdgeRoute: %v", err)
				}
				return
			}
			if !isConfigError(err) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkEdgeRoute: err = %v, want a configuration error containing %q", err, tc.wantErr)
			}
		})
	}
}

// TestApplyTagRulesRoundTrip checks that the internal-route tag rules add one
// rule per production rule, that the production rules are untouched, and that
// stripping them restores the route exactly.
func TestApplyTagRulesRoundTrip(t *testing.T) {
	exp := splitExperiment("experiment-dyn-internal", "internal.example.com", 10)
	exp.Spec.ExperimentGroup = new("checkout-v2")
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
		pathRule("/api", prodRef("prod-api", nil)),
		pathRule("/", prodRef("prod", nil)),
	}}}
	original := route.DeepCopy().Spec.Rules

	if err := applyTagRules(route, exp); err != nil {
		t.Fatalf("applyTagRules: %v", err)
	}
	if len(route.Spec.Rules) != 4 {
		t.Fatalf("rules = %d, want 4 (two production, two tag)", len(route.Spec.Rules))
	}
	if !reflect.DeepEqual(route.Spec.Rules[:2], original[:2]) {
		t.Fatal("applyTagRules changed a production rule")
	}
	for _, rule := range route.Spec.Rules[2:] {
		if !ownsRule(rule, exp) {
			t.Fatalf("tag rule %v lacks the experiment prefix", rule.Name)
		}
		if len(rule.Matches) == 0 || len(rule.Matches[0].Headers) == 0 {
			t.Fatal("tag rule has no header match")
		}
		h := rule.Matches[0].Headers[len(rule.Matches[0].Headers)-1]
		if string(h.Name) != groupHeader || h.Value != "checkout-v2" {
			t.Fatalf("tag rule header = %s=%s, want %s=checkout-v2", h.Name, h.Value, groupHeader)
		}
		if ref := rule.BackendRefs[0]; string(ref.Name) != serviceNameFor(exp) || len(ref.Filters) != 0 {
			t.Fatalf("tag rule backend = %s with %d filters, want the experiment Service with none",
				ref.Name, len(ref.Filters))
		}
	}

	stripTagRules(route, exp)
	if !reflect.DeepEqual(route.Spec.Rules, original) {
		t.Fatal("stripTagRules did not restore the route")
	}
}

// TestInternalRouteFor checks that exactly one internal route must list the
// host; edge routes and routes for other hosts do not count.
func TestInternalRouteFor(t *testing.T) {
	internal := gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "int",
		Annotations: map[string]string{annotationTagRole: tagRoleInternal}},
		Spec: gatewayv1.HTTPRouteSpec{Hostnames: []gatewayv1.Hostname{"svc.example.com"}}}
	edge := gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: testEdgeRoute,
		Annotations: map[string]string{annotationTagRole: tagRoleEdge}},
		Spec: gatewayv1.HTTPRouteSpec{Hostnames: []gatewayv1.Hostname{"svc.example.com"}}}
	other := gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "other",
		Annotations: map[string]string{annotationTagRole: tagRoleInternal}},
		Spec: gatewayv1.HTTPRouteSpec{Hostnames: []gatewayv1.Hostname{"else.example.com"}}}

	if got, err := internalRouteFor([]gatewayv1.HTTPRoute{edge, internal, other}, "svc.example.com"); err != nil || got.Name != "int" {
		t.Fatalf("internalRouteFor = %v, %v; want route int", got, err)
	}
	if _, err := internalRouteFor([]gatewayv1.HTTPRoute{edge}, "svc.example.com"); !isConfigError(err) {
		t.Fatalf("no internal route: err = %v, want a configuration error", err)
	}
	dup := internal
	dup.Name = "int2"
	if _, err := internalRouteFor([]gatewayv1.HTTPRoute{internal, dup}, "svc.example.com"); !isConfigError(err) {
		t.Fatalf("two internal routes: err = %v, want a configuration error", err)
	}
}

var _ = Describe("Grouped experiment routing", func() {
	const host = "tags.example.com"

	BeforeEach(func() {
		Expect(installHTTPRouteCRD()).To(Succeed())
	})

	createRouteWithRole := func(ctx context.Context, name, role string, rules ...gatewayv1.HTTPRouteRule) {
		GinkgoHelper()
		route := &gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace,
				Annotations: map[string]string{annotationTagRole: role}},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: testParentRefs(),
				Hostnames:       []gatewayv1.Hostname{host},
				Rules:           rules,
			},
		}
		Expect(k8sClient.Create(ctx, route)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), route) })
		setAccepted(ctx, name, metav1.ConditionTrue)
	}
	stripped := func(path string) gatewayv1.HTTPRouteRule {
		rule := pathRule(path, prodRef("prod", nil))
		rule.Filters = []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
			RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
				Remove: []string{groupHeader, groupBaggage},
			},
		}}
		return rule
	}

	It("keeps tag matches off the edge and places them on the internal route", func(ctx context.Context) {
		createRouteWithRole(ctx, "tags-edge", tagRoleEdge, stripped("/"))
		createRouteWithRole(ctx, "tags-internal", tagRoleInternal, pathRule("/", prodRef("prod", nil)))
		exp := splitExperiment("experiment-dyn-tags", host, 10)
		exp.Spec.ExperimentGroup = new("checkout-v2")
		r := &gatewayRouter{r: &ExperimentReconciler{Client: k8sClient, TrafficBackend: TrafficBackendGateway,
			podsReady:          podsAlwaysReady,
			GroupEdgeIsolation: true}}

		original := getRoute(ctx, "tags-edge").Spec
		Expect(r.ReconcileSplit(ctx, exp)).To(Succeed())

		edge := getRoute(ctx, "tags-edge")
		Expect(edge.Spec.Rules).To(HaveLen(1), "no tag match rule on the edge")
		rule := edge.Spec.Rules[0]
		Expect(rule.Filters).To(BeEmpty(), "the strip moves off the weighted rule")
		Expect(rule.BackendRefs).To(HaveLen(2))
		Expect(rule.BackendRefs[0].Filters).To(HaveLen(1))
		Expect(isRefStripFilter(rule.BackendRefs[0].Filters[0])).To(BeTrue(), "production ref strips the tag")
		Expect(rule.BackendRefs[1].Filters).To(Equal([]gatewayv1.HTTPRouteFilter{groupTagFilter("checkout-v2")}))
		internal := getRoute(ctx, "tags-internal")
		Expect(internal.Spec.Rules).To(HaveLen(2))
		Expect(ownsRule(internal.Spec.Rules[1], exp)).To(BeTrue())

		By("reconciling again, which restores, checks and applies to the same spec")
		Expect(r.ReconcileSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "tags-edge").Spec).To(Equal(edge.Spec))

		Expect(r.CleanupSplit(ctx, exp)).To(Succeed())
		Expect(getRoute(ctx, "tags-internal").Spec.Rules).To(HaveLen(1))
		Expect(getRoute(ctx, "tags-edge").Spec).To(Equal(original), "cleanup gives back the platform's route")
	})

	It("reports a configuration error and changes no route without an internal route", func(ctx context.Context) {
		createRouteWithRole(ctx, "tags-edge-only", tagRoleEdge, stripped("/"))
		exp := splitExperiment("experiment-dyn-tags-none", host, 10)
		exp.Spec.ExperimentGroup = new("checkout-v2")
		r := &gatewayRouter{r: &ExperimentReconciler{Client: k8sClient, TrafficBackend: TrafficBackendGateway,
			podsReady:          podsAlwaysReady,
			GroupEdgeIsolation: true}}

		err := r.ReconcileSplit(ctx, exp)
		Expect(isConfigError(err)).To(BeTrue(), "got %v", err)
		Expect(err.Error()).To(ContainSubstring(tagRoleInternal))
		route := getRoute(ctx, "tags-edge-only")
		Expect(route.Spec.Rules[0].BackendRefs).To(HaveLen(1))
		Expect(route.Annotations).NotTo(HaveKey(annotationSplit))
	})
})

// TestOwnsRuleIgnoresLongerNames checks the prefix collision: the rules of
// checkout-v2 share the text "expo-checkout-" with checkout, and removing the
// rules of checkout must not touch them.
func TestOwnsRuleIgnoresLongerNames(t *testing.T) {
	checkout := splitExperiment("checkout", "a.example.com", 10)
	checkout11 := splitExperiment("checkout-1", "a.example.com", 10)
	rule := func(name string) gatewayv1.HTTPRouteRule {
		r := pathRule("/", prodRef("prod", nil))
		r.Name = new(gatewayv1.SectionName(name))
		return r
	}
	cases := []struct {
		name string
		exp  *experimentalv1.Experiment
		rule string
		want bool
	}{
		{"own rule", checkout, "expo-checkout-0", true},
		{"own rule with a larger index", checkout, "expo-checkout-12", true},
		{"longer name with a dash", checkout, "expo-checkout-v2-0", false},
		{"longer name with digits", checkout, "expo-checkout-1-0", false},
		{"digits name owns its rule", checkout11, "expo-checkout-1-0", true},
		{"shorter experiment does not own digits name", checkout, "expo-checkout-1", true},
		{"no index", checkout, "expo-checkout-", false},
		{"unrelated rule", checkout, "rule-0", false},
	}
	for _, tc := range cases {
		if got := ownsRule(rule(tc.rule), tc.exp); got != tc.want {
			t.Errorf("%s: ownsRule(%q, %s) = %v, want %v", tc.name, tc.rule, tc.exp.Name, got, tc.want)
		}
	}
	if ownsRule(gatewayv1.HTTPRouteRule{}, checkout) {
		t.Error("a rule without a name is owned by no experiment")
	}

	// The end-to-end effect: stripping checkout keeps checkout-v2's rule.
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
		rule("expo-checkout-v2-0"), rule("expo-checkout-0"),
	}}}
	stripTagRules(route, checkout)
	if len(route.Spec.Rules) != 1 || string(*route.Spec.Rules[0].Name) != "expo-checkout-v2-0" {
		t.Fatalf("stripTagRules(checkout) removed the wrong rules: %v", route.Spec.Rules)
	}
}

// TestTagPropagationExamples decodes the examples that the tag propagation guide
// includes, so they stay valid. It also checks that each grouped host has the
// edge and internal routes the controller needs, and that each edge route
// passes the controller's strip check.
func TestTagPropagationExamples(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "tag-propagation")
	docs := func(name string) []string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for d := range strings.SplitSeq(string(data), "\n---\n") {
			if strings.TrimSpace(strings.ReplaceAll(d, "\n", " ")) != "" {
				out = append(out, d)
			}
		}
		return out
	}

	// experiments.yaml is an experiment file, the format expo apply reads; the
	// CLI tests check that it applies. Only host and group matter here.
	type entry struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		experimentalv1.ExperimentSpec
	}
	file := struct {
		Globals     entry   `json:"globals"`
		Experiments []entry `json:"experiments"`
	}{}
	data, err := os.ReadFile(filepath.Join(dir, "experiments.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.UnmarshalStrict(data, &file); err != nil {
		t.Fatalf("experiments.yaml: %v", err)
	}
	exps := make([]experimentalv1.Experiment, 0, len(file.Experiments))
	for _, e := range file.Experiments {
		exp := experimentalv1.Experiment{Spec: e.ExperimentSpec}
		exp.Name = e.Name
		if exp.Spec.ExperimentGroup == nil {
			exp.Spec.ExperimentGroup = file.Globals.ExperimentGroup
		}
		if exp.Spec.ExperimentGroup == nil || *exp.Spec.ExperimentGroup == "" {
			t.Fatalf("experiment %s has no experimentGroup", exp.Name)
		}
		if exp.Spec.Host == nil {
			t.Fatalf("experiment %s has no host", exp.Name)
		}
		exps = append(exps, exp)
	}
	if len(exps) == 0 {
		t.Fatal("experiments.yaml lists no experiments")
	}

	var routes []gatewayv1.HTTPRoute
	for _, name := range []string{"edge-routes.yaml", "internal-routes.yaml"} {
		for _, d := range docs(name) {
			route := gatewayv1.HTTPRoute{}
			if err := yaml.UnmarshalStrict([]byte(d), &route); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			routes = append(routes, route)
		}
	}

	for i := range routes {
		if routeRole(&routes[i]) == tagRoleEdge {
			if err := checkEdgeRoute(&routes[i]); err != nil {
				t.Errorf("edge route %s: %v", routes[i].Name, err)
			}
		}
	}
	for _, exp := range exps {
		host := *exp.Spec.Host
		var edges []string
		for i := range routes {
			if routeRole(&routes[i]) == tagRoleEdge && routeServesHost(&routes[i], host) {
				edges = append(edges, routes[i].Name)
			}
		}
		if len(edges) != 1 {
			t.Errorf("experiment %s: edge routes for %s = %v, want one", exp.Name, host, edges)
		}
		if _, err := internalRouteFor(routes, host); err != nil {
			t.Errorf("experiment %s: %v", exp.Name, err)
		}
	}

	values := map[string]map[string]any{}
	data, err = os.ReadFile(filepath.Join(dir, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatalf("values.yaml: %v", err)
	}
	if values["manager"]["trafficBackend"] != TrafficBackendGateway || values["manager"]["groupEdgeIsolation"] != true {
		t.Fatalf("values.yaml manager = %v, want the gateway backend and groupEdgeIsolation", values["manager"])
	}
}
