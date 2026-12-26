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
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	statusHost  = "status.example.com"
	statusRoute = "status-route"
	// sharedParent is testGateway in another namespace.
	sharedParent = "prod-ns/" + testGateway
)

// errorReason returns the condition reason err carries, or "" when it is not a
// configuration error.
func errorReason(err error) string {
	if cfgErr, ok := errors.AsType[*trafficConfigError](err); ok {
		return cfgErr.Reason()
	}
	return ""
}

func TestTrafficConfigErrorReason(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{configErrorf("bad field %d", 1), reasonTrafficConfigError},
		{&trafficConfigError{msg: "no reason set"}, reasonTrafficConfigError},
		{configErrorWithReason(reasonNoMatchingRoute, "no route"), reasonNoMatchingRoute},
		{errors.New("API failure"), ""},
	} {
		wrapped := fmt.Errorf("split mode: %w", fmt.Errorf("gateway backend: %w", tc.err))
		if got := errorReason(wrapped); got != tc.want {
			t.Errorf("reason of %q = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestExaminedParent(t *testing.T) {
	ref := func(namespace, name string) gatewayv1.ParentReference {
		r := gatewayv1.ParentReference{Name: gatewayv1.ObjectName(name)}
		if namespace != "" {
			r.Namespace = new(gatewayv1.Namespace(namespace))
		}
		return r
	}
	status := func(r gatewayv1.ParentReference, condType string, s metav1.ConditionStatus) gatewayv1.RouteParentStatus {
		return gatewayv1.RouteParentStatus{ParentRef: r,
			Conditions: []metav1.Condition{{Type: condType, Status: s}}}
	}
	const accepted = string(gatewayv1.RouteConditionAccepted)
	local, shared := ref("", "local"), ref("prod-ns", "shared-gw")
	for _, tc := range []struct {
		name     string
		refs     []gatewayv1.ParentReference
		parents  []gatewayv1.RouteParentStatus
		want     string
		accepted bool
	}{
		{"no parentRefs", nil, nil, "", false},
		{"no status yet", []gatewayv1.ParentReference{shared}, nil, sharedParent, false},
		{"rejected", []gatewayv1.ParentReference{local},
			[]gatewayv1.RouteParentStatus{status(local, accepted, metav1.ConditionFalse)}, "team/local", false},
		{"other condition only", []gatewayv1.ParentReference{local},
			[]gatewayv1.RouteParentStatus{status(local, "ResolvedRefs", metav1.ConditionTrue)}, "team/local", false},
		{"second parent accepts", []gatewayv1.ParentReference{local, shared},
			[]gatewayv1.RouteParentStatus{status(local, accepted, metav1.ConditionFalse),
				status(shared, accepted, metav1.ConditionTrue)}, sharedParent, true},
	} {
		route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: "team"}}
		route.Spec.ParentRefs = tc.refs
		route.Status.Parents = tc.parents
		if got, ok := examinedParent(route); got != tc.want || ok != tc.accepted {
			t.Errorf("%s: examinedParent = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.accepted)
		}
	}
}

func statusScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme, experimentalv1.AddToScheme, gatewayv1.Install,
	} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// TestMissingHTTPRouteKind covers both ways a removed CRD shows: a List that
// fails, and the manager's cache, whose List is empty while a live read fails.
func TestMissingHTTPRouteKind(t *testing.T) {
	s := statusScheme(t)
	failing := func(err error) client.Client {
		return fake.NewClientBuilder().WithScheme(s).WithInterceptorFuncs(interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return err
			},
		}).Build()
	}
	empty := fake.NewClientBuilder().WithScheme(s).Build()
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: gatewayv1.GroupName, Kind: "HTTPRoute"}}
	notFound := apierrors.NewNotFound(schema.GroupResource{Group: gatewayv1.GroupName, Resource: httpRouteResource}, "")

	for _, tc := range []struct {
		name   string
		cached client.Client
		live   client.Reader
		want   string
	}{
		{"no mapping for the kind", failing(noMatch), empty, reasonCRDsMissing},
		{"API server answers 404", failing(notFound), empty, reasonCRDsMissing},
		{"empty cache, kind gone", empty, failing(notFound), reasonCRDsMissing},
		{"empty cache, kind served", empty, empty, reasonNoMatchingRoute},
		{"API failure", failing(errors.New("timeout")), empty, ""},
	} {
		r := &ExperimentReconciler{Client: tc.cached, APIReader: tc.live, TrafficBackend: TrafficBackendGateway}
		err := r.trafficRouter().ReconcileSplit(context.Background(), splitExperiment("experiment-dyn-kind", statusHost, 10))
		if err == nil || errorReason(err) != tc.want {
			t.Errorf("%s: err = %v with reason %q, want reason %q", tc.name, err, errorReason(err), tc.want)
		}
	}
}

// TestTrafficRoutedReasons checks that the reconciler reports the reason each
// router error carries, and TrafficError for any other error.
func TestTrafficRoutedReasons(t *testing.T) {
	s := statusScheme(t)
	for _, tc := range []struct {
		err    error
		status metav1.ConditionStatus
		want   string
	}{
		{nil, metav1.ConditionTrue, "TrafficReady"},
		{configErrorf("x"), metav1.ConditionFalse, "TrafficConfigError"},
		{configErrorWithReason(reasonNoMatchingRoute, "x"), metav1.ConditionFalse, "NoMatchingRoute"},
		{configErrorWithReason(reasonParentNotAccepted, "x"), metav1.ConditionFalse, "ParentNotAccepted"},
		{configErrorWithReason(reasonCRDsMissing, "x"), metav1.ConditionFalse, "CRDsMissing"},
		{errors.New("x"), metav1.ConditionFalse, "TrafficError"},
	} {
		exp := splitExperiment("experiment-dyn-reasons", statusHost, 10)
		exp.UID = "reasons"
		c := fake.NewClientBuilder().WithScheme(s).WithObjects(exp).Build()
		r := &ExperimentReconciler{Client: c, Scheme: s, Router: &recordingRouter{err: tc.err}}
		if err := r.reconcileResources(context.Background(), exp, nil); !errors.Is(err, tc.err) {
			t.Fatalf("%s: reconcileResources = %v, want %v", tc.want, err, tc.err)
		}
		cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
		if cond == nil || cond.Status != tc.status || cond.Reason != tc.want {
			t.Errorf("TrafficRouted = %+v, want %s/%s", cond, tc.status, tc.want)
		}
	}
}

// TestTrafficStatusAndEvents follows one stored experiment through Reconcile:
// its route is first not accepted, then accepted, then the experiment is
// disabled.
func TestTrafficStatusAndEvents(t *testing.T) {
	ctx := context.Background()
	s := statusScheme(t)
	exp := splitExperiment("experiment-dyn-events", statusHost, 10)
	exp.UID = "events"
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: statusRoute, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{
				Namespace: new(gatewayv1.Namespace("prod-ns")), Name: testGateway,
			}}},
			Hostnames: []gatewayv1.Hostname{statusHost},
			Rules:     []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(exp, route, programmedGatewayIn("prod-ns"), readyWorkload(exp)).
		WithStatusSubresource(append(workloadStatusKinds(), exp, route)...).Build()
	recorder := events.NewFakeRecorder(10)
	r := &ExperimentReconciler{Client: c, Scheme: s, TrafficBackend: TrafficBackendGateway, Recorder: recorder}
	key := client.ObjectKeyFromObject(exp)

	reconcile := func(wantErr string) *experimentalv1.Experiment {
		t.Helper()
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		if got := errorReason(err); got != wantErr || (wantErr == "" && err != nil) {
			t.Fatalf("Reconcile error = %v, want reason %q", err, wantErr)
		}
		stored := &experimentalv1.Experiment{}
		if err := c.Get(ctx, key, stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	wantEvent := func(prefix string) {
		t.Helper()
		if prefix != "" {
			select {
			case got := <-recorder.Events:
				if !strings.HasPrefix(got, prefix) {
					t.Fatalf("event %q, want prefix %q", got, prefix)
				}
			default:
				t.Fatalf("no event, want %q", prefix)
			}
		}
		select {
		case got := <-recorder.Events:
			t.Fatalf("unexpected event %q", got)
		default:
		}
	}
	wantRoute := func(exp *experimentalv1.Experiment) {
		t.Helper()
		got := exp.Status.Traffic
		if got == nil || got.Backend != TrafficBackendGateway || got.Route == nil ||
			got.Route.Name != statusRoute || got.Route.ParentRef != sharedParent {
			t.Fatalf("status.traffic = %+v, want gateway with the route and its parent", got)
		}
	}

	stored := reconcile(reasonParentNotAccepted)
	wantRoute(stored)
	cond := meta.FindStatusCondition(stored.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ParentNotAccepted" ||
		!strings.Contains(cond.Message, sharedParent) {
		t.Fatalf("TrafficRouted = %+v, want False/ParentNotAccepted naming the parent", cond)
	}
	wantEvent("Warning ParentNotAccepted")
	live := &gatewayv1.HTTPRoute{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(route), live); err != nil {
		t.Fatal(err)
	}
	if got := ruleWeights(live.Spec.Rules[0]); len(got) != 1 || got[0] != 1 {
		t.Fatalf("weights = %v, want only the platform backend on an unaccepted route", got)
	}

	reconcile(reasonParentNotAccepted)
	wantEvent("")

	live.Status.Parents = []gatewayv1.RouteParentStatus{{
		ParentRef: live.Spec.ParentRefs[0],
		Conditions: []metav1.Condition{{
			Type: string(gatewayv1.RouteConditionAccepted), Status: metav1.ConditionTrue,
		}},
	}}
	if err := c.Status().Update(ctx, live); err != nil {
		t.Fatal(err)
	}
	stored = reconcile("")
	wantRoute(stored)
	wantEvent("Normal TrafficReady")
	stored = reconcile("")
	wantEvent("")

	stored.Spec.Enabled = new(false)
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	stored = reconcile("")
	if got := stored.Status.Traffic; got == nil || got.Backend != TrafficBackendGateway || got.Route != nil {
		t.Fatalf("status.traffic of a disabled experiment = %+v, want the backend only", got)
	}
	wantEvent("")
}

func TestTrafficStatusUnderNginx(t *testing.T) {
	ctx := context.Background()
	s := statusScheme(t)
	exp := splitExperiment("experiment-dyn-nginx", statusHost, 10)
	exp.UID = "nginx"
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(exp, readyWorkload(exp)).
		WithStatusSubresource(append(workloadStatusKinds(), exp)...).Build()
	r := &ExperimentReconciler{Client: c, Scheme: s}
	key := client.ObjectKeyFromObject(exp)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, exp); err != nil {
		t.Fatal(err)
	}
	if got := exp.Status.Traffic; got == nil || got.Backend != TrafficBackendNginx || got.Route != nil {
		t.Fatalf("status.traffic = %+v, want nginx and no route", got)
	}
}

func TestTrafficEventNoteIsBounded(t *testing.T) {
	recorder := events.NewFakeRecorder(1)
	r := &ExperimentReconciler{Recorder: recorder}
	exp := splitExperiment("experiment-dyn-note", statusHost, 10)
	setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse,
		reasonTrafficConfigError, strings.Repeat("é", maxEventNote))
	r.emitTrafficEvent(exp, &experimentalv1.ExperimentStatus{})
	note := strings.TrimPrefix(<-recorder.Events, "Warning TrafficConfigError ")
	if len(note) > maxEventNote || strings.Trim(note, "é") != "" {
		t.Fatalf("note has %d bytes, want at most %d of whole characters", len(note), maxEventNote)
	}
}

var _ = Describe("Gateway route acceptance", func() {
	BeforeEach(func() {
		Expect(installHTTPRouteCRD()).To(Succeed())
	})

	It("should tell a missing route from several routes", func(ctx context.Context) {
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway,
			podsReady: podsAlwaysReady}
		exp := splitExperiment("experiment-dyn-gw-reason", "gw-reason.example.com", 10)
		Expect(errorReason(r.trafficRouter().ReconcileSplit(ctx, exp))).To(Equal(reasonNoMatchingRoute))
		Expect(exp.Status.Traffic).To(BeNil(), "no route was examined")

		createRoute(ctx, "gw-reason-a", "gw-reason.example.com", pathRule("/", prodRef("prod", nil)))
		createRoute(ctx, "gw-reason-b", "gw-reason.example.com", pathRule("/", prodRef("prod", nil)))
		Expect(errorReason(r.trafficRouter().ReconcileSplit(ctx, exp))).To(Equal(reasonTrafficConfigError))
	})

	It("should store the route and reason of an unaccepted parent, and recover", func(ctx context.Context) {
		const name = "gw-accept"
		createPendingRoute(ctx, name, "gw-accept.example.com", pathRule("/", prodRef("prod", nil)))

		// Stored in none mode, so the suite's nginx manager never routes it.
		key := types.NamespacedName{Name: "experiment-dyn-gw-accept", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), exp) })
		exp.Spec.Traffic = experimentalv1.TrafficModeSplit
		exp.Spec.Host = new("gw-accept.example.com")
		exp.Spec.TrafficPercent = new(int32(10))
		r := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), TrafficBackend: TrafficBackendGateway,
			podsReady: podsAlwaysReady}

		err := r.reconcileResources(ctx, exp, nil)
		Expect(errorReason(err)).To(Equal(reasonParentNotAccepted), "got %v", err)
		Expect(ruleWeights(getRoute(ctx, name).Spec.Rules[0])).To(Equal([]int32{1}),
			"the route keeps its platform backend until a parent accepts it")

		By("keeping status.traffic through the API server, which prunes unknown fields")
		var stored *experimentalv1.Experiment
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			stored = &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, stored); err != nil {
				return err
			}
			stored.Status = *exp.Status.DeepCopy()
			return k8sClient.Status().Update(ctx, stored)
		})).To(Succeed())
		Expect(stored.Status.Traffic).To(Equal(&experimentalv1.TrafficStatus{
			Backend: TrafficBackendGateway,
			Route:   &experimentalv1.RouteStatus{Name: name, ParentRef: testNamespace + "/" + testGateway},
		}))
		cond := meta.FindStatusCondition(stored.Status.Conditions, experimentalv1.ConditionTrafficRouted)
		Expect(cond).To(HaveField("Status", metav1.ConditionFalse))
		Expect(cond).To(HaveField("Reason", "ParentNotAccepted"))

		By("staying unrouted when the parent rejects the route")
		setAccepted(ctx, name, metav1.ConditionFalse)
		Expect(errorReason(r.reconcileResources(ctx, exp, nil))).To(Equal(reasonParentNotAccepted))

		By("becoming ready when the parent accepts")
		setAccepted(ctx, name, metav1.ConditionTrue)
		Expect(r.reconcileResources(ctx, exp, nil)).To(Succeed())
		Expect(ruleWeights(getRoute(ctx, name).Spec.Rules[0])).To(Equal([]int32{90, 10}))
		cond = meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
		Expect(cond).To(HaveField("Status", metav1.ConditionTrue))
		Expect(cond).To(HaveField("Reason", "TrafficReady"))
	})
})
