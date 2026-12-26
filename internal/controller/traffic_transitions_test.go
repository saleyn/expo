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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	eventsv1 "k8s.io/api/events/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// transitionFixture reconciles one split experiment and its route on a fake
// client.
type transitionFixture struct {
	t        *testing.T
	c        client.Client
	r        *ExperimentReconciler
	recorder *events.FakeRecorder
	key      client.ObjectKey
}

func newTransitionFixture(t *testing.T, funcs interceptor.Funcs) *transitionFixture {
	t.Helper()
	s := statusScheme(t)
	exp := splitExperiment("experiment-dyn-transition", statusHost, 10)
	exp.UID = "transition"
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: statusRoute, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: testParentRefs(),
			Hostnames:       []gatewayv1.Hostname{statusHost},
			Rules:           []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithObjects(exp, route, gatewayFor(metav1.ConditionTrue), readyWorkload(exp)).
		WithStatusSubresource(append(workloadStatusKinds(), exp, route)...).WithInterceptorFuncs(funcs).Build()
	recorder := events.NewFakeRecorder(10)
	return &transitionFixture{t: t, c: c, recorder: recorder, key: client.ObjectKeyFromObject(exp),
		r: &ExperimentReconciler{Client: c, Scheme: s, TrafficBackend: TrafficBackendGateway, Recorder: recorder}}
}

func (f *transitionFixture) accept(status metav1.ConditionStatus) {
	f.t.Helper()
	route := &gatewayv1.HTTPRoute{}
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: statusRoute, Namespace: testNamespace}, route); err != nil {
		f.t.Fatal(err)
	}
	route.Status.Parents = []gatewayv1.RouteParentStatus{{
		ParentRef:  route.Spec.ParentRefs[0],
		Conditions: []metav1.Condition{{Type: string(gatewayv1.RouteConditionAccepted), Status: status}},
	}}
	if err := f.c.Status().Update(context.Background(), route); err != nil {
		f.t.Fatal(err)
	}
}

// reconcile runs one pass, checks the reason of its error, and returns the
// result with the stored experiment.
func (f *transitionFixture) reconcile(wantReason string) (ctrl.Result, *experimentalv1.Experiment) {
	f.t.Helper()
	result, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: f.key})
	if got := errorReason(err); got != wantReason || (wantReason == "" && err != nil) {
		f.t.Fatalf("Reconcile error = %v, want reason %q", err, wantReason)
	}
	exp := &experimentalv1.Experiment{}
	if err := f.c.Get(context.Background(), f.key, exp); err != nil {
		f.t.Fatal(err)
	}
	return result, exp
}

// drain returns the events emitted since the last call.
func (f *transitionFixture) drain() []string {
	var got []string
	for {
		select {
		case e := <-f.recorder.Events:
			got = append(got, e)
		default:
			return got
		}
	}
}

func (f *transitionFixture) wantOneEvent(prefix string) {
	f.t.Helper()
	if got := f.drain(); len(got) != 1 || !strings.HasPrefix(got[0], prefix) {
		f.t.Fatalf("events = %q, want one starting with %q", got, prefix)
	}
}

func TestEventWhenRoutedExperimentLosesItsParent(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	f.accept(metav1.ConditionTrue)
	f.reconcile("")
	f.wantOneEvent("Normal TrafficReady")

	f.accept(metav1.ConditionFalse)
	_, exp := f.reconcile(reasonParentNotAccepted)
	if !meta.IsStatusConditionFalse(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted) {
		t.Fatal("TrafficRouted is not False after the parent rejected the route")
	}
	f.wantOneEvent("Warning ParentNotAccepted")
}

// TestNoEventWhenStatusWriteConflicts checks that a transition that was not
// stored emits nothing, and that the retry emits it once.
func TestNoEventWhenStatusWriteConflicts(t *testing.T) {
	conflicts := 1
	f := newTransitionFixture(t, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object,
			opts ...client.SubResourceUpdateOption) error {
			if _, ok := obj.(*experimentalv1.Experiment); ok && conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Resource: "experiments"}, obj.GetName(), nil)
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
	f.accept(metav1.ConditionTrue)

	result, _ := f.reconcile("")
	if result.RequeueAfter == 0 {
		t.Fatal("a status conflict must requeue")
	}
	if got := f.drain(); len(got) != 0 {
		t.Fatalf("events after a failed status write = %q, want none", got)
	}
	f.reconcile("")
	f.wantOneEvent("Normal TrafficReady")
}

func TestStatusRouteClearedWhenHostMatchesNoRoute(t *testing.T) {
	f := newTransitionFixture(t, interceptor.Funcs{})
	f.accept(metav1.ConditionTrue)
	_, exp := f.reconcile("")
	if exp.Status.Traffic == nil || exp.Status.Traffic.Route == nil {
		t.Fatalf("status.traffic = %+v, want a route", exp.Status.Traffic)
	}

	exp.Spec.Host = new("moved.example.com")
	if err := f.c.Update(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	_, exp = f.reconcile(reasonNoMatchingRoute)
	if got := exp.Status.Traffic; got == nil || got.Backend != TrafficBackendGateway || got.Route != nil {
		t.Fatalf("status.traffic = %+v, want the backend and no route", got)
	}
}

func TestRouteWithoutParentRefs(t *testing.T) {
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: statusRoute, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			Hostnames: []gatewayv1.Hostname{statusHost},
			Rules:     []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
		},
	}
	c := fake.NewClientBuilder().WithScheme(statusScheme(t)).WithObjects(route).Build()
	r := &ExperimentReconciler{Client: c, TrafficBackend: TrafficBackendGateway}
	exp := splitExperiment("experiment-dyn-orphan", statusHost, 10)

	err := r.trafficRouter().ReconcileSplit(context.Background(), exp)
	if errorReason(err) != reasonParentNotAccepted || !strings.Contains(err.Error(), "names no parent Gateway") {
		t.Fatalf("err = %v, want ParentNotAccepted saying the route names no parent", err)
	}
	if got := exp.Status.Traffic.Route; got == nil || got.Name != statusRoute || got.ParentRef != "" {
		t.Fatalf("status route = %+v, want the name and an empty parentRef", got)
	}
}

// TestGroupedExperimentWithUnacceptedParent checks that the edge weights and
// the internal route's tag rules are both held back until the parent accepts.
func TestGroupedExperimentWithUnacceptedParent(t *testing.T) {
	ctx := context.Background()
	route := func(name, role string) *gatewayv1.HTTPRoute {
		rule := pathRule("/", prodRef("prod", nil))
		if role == tagRoleEdge {
			rule.Filters = []gatewayv1.HTTPRouteFilter{refStripFilter()}
		}
		return &gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace,
				Annotations: map[string]string{annotationTagRole: role}},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: testParentRefs(),
				Hostnames:       []gatewayv1.Hostname{statusHost},
				Rules:           []gatewayv1.HTTPRouteRule{rule},
			},
		}
	}
	edge, internal := route("group-edge", tagRoleEdge), route("group-internal", tagRoleInternal)
	c := fake.NewClientBuilder().WithScheme(statusScheme(t)).WithObjects(edge, internal).Build()
	r := &ExperimentReconciler{Client: c, TrafficBackend: TrafficBackendGateway, GroupEdgeIsolation: true}
	exp := splitExperiment("experiment-dyn-group", statusHost, 10)
	exp.Spec.ExperimentGroup = new("checkout-v2")

	if err := r.trafficRouter().ReconcileSplit(ctx, exp); errorReason(err) != reasonParentNotAccepted {
		t.Fatalf("err = %v, want ParentNotAccepted", err)
	}
	for _, rt := range []*gatewayv1.HTTPRoute{edge, internal} {
		if err := c.Get(ctx, client.ObjectKeyFromObject(rt), rt); err != nil {
			t.Fatal(err)
		}
	}
	if len(edge.Spec.Rules[0].BackendRefs) != 1 {
		t.Error("the edge route is weighted before the parent accepts it")
	}
	if hasTagRules(internal, exp) {
		t.Error("the internal route has tag rules before the parent accepts the edge")
	}
	if got := exp.Status.Traffic.Route.Name; got != edge.Name {
		t.Errorf("status route = %q, want the edge route", got)
	}
}

// This spec runs its own API server: the suite's manager uses the nginx backend
// and would reconcile the same Experiment. The manager here has only the
// permissions of the generated manager role.
var _ = Describe("Gateway backend manager", func() {
	It("should follow route acceptance through its watch and store Events", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		routeCRD, err := httpRouteCRDPath()
		Expect(err).NotTo(HaveOccurred())
		gatewayCRD := filepath.Join(filepath.Dir(routeCRD), "gateway.networking.k8s.io_gateways.yaml")
		env := &envtest.Environment{
			CRDDirectoryPaths:     []string{filepath.Join("..", "..", configVolumeName, "crd", "bases"), routeCRD, gatewayCRD},
			ErrorIfCRDPathMissing: true,
			BinaryAssetsDirectory: getFirstFoundEnvTestBinaryDir(),
		}
		admin, err := env.Start()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			cancel()
			Expect(env.Stop()).To(Succeed())
		})
		c, err := client.New(admin, client.Options{Scheme: clientgoscheme.Scheme})
		Expect(err).NotTo(HaveOccurred())

		By("binding the generated manager role to the manager's user")
		data, err := os.ReadFile(filepath.Join("..", "..", configVolumeName, "rbac", "role.yaml"))
		Expect(err).NotTo(HaveOccurred())
		role := &rbacv1.ClusterRole{}
		Expect(yaml.UnmarshalStrict(data, role)).To(Succeed())
		Expect(c.Create(ctx, role)).To(Succeed())
		const user = "expo-manager"
		Expect(c.Create(ctx, &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: user},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
			Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: user}},
		})).To(Succeed())
		limited, err := env.AddUser(envtest.User{Name: user}, nil)
		Expect(err).NotTo(HaveOccurred())

		mgr, err := ctrl.NewManager(limited.Config(), ctrl.Options{
			Scheme:  clientgoscheme.Scheme,
			Cache:   CacheOptions(),
			Metrics: metricsserver.Options{BindAddress: "0"},
			// The suite's manager already uses the controller's name.
			Controller: config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect((&ExperimentReconciler{
			Client:         mgr.GetClient(),
			Scheme:         mgr.GetScheme(),
			APIReader:      mgr.GetAPIReader(),
			TrafficBackend: TrafficBackendGateway,
			Recorder:       mgr.GetEventRecorder("experiment-controller"),
		}).SetupWithManager(mgr)).To(Succeed())
		go func() {
			defer GinkgoRecover()
			Expect(mgr.Start(ctx)).To(Succeed())
		}()

		route := &gatewayv1.HTTPRoute{
			ObjectMeta: metav1.ObjectMeta{Name: statusRoute, Namespace: testNamespace},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: testParentRefs(),
				Hostnames:       []gatewayv1.Hostname{statusHost},
				Rules:           []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
			},
		}
		Expect(c.Create(ctx, route)).To(Succeed())
		Expect(ensureProgrammedGateway(ctx, c)).To(Succeed())
		exp := splitExperiment("experiment-dyn-watch", statusHost, 10)
		Expect(c.Create(ctx, exp)).To(Succeed())

		reason := func() string {
			got := &experimentalv1.Experiment{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(exp), got); err != nil {
				return err.Error()
			}
			cond := meta.FindStatusCondition(got.Status.Conditions, experimentalv1.ConditionTrafficRouted)
			if cond == nil {
				return ""
			}
			return cond.Reason
		}
		accept := func(status metav1.ConditionStatus) {
			GinkgoHelper()
			Eventually(func() error {
				if err := c.Get(ctx, client.ObjectKeyFromObject(route), route); err != nil {
					return err
				}
				route.Status.Parents = []gatewayv1.RouteParentStatus{{
					ParentRef:      route.Spec.ParentRefs[0],
					ControllerName: "example.com/gateway-controller",
					Conditions: []metav1.Condition{{
						Type: string(gatewayv1.RouteConditionAccepted), Status: status,
						Reason: "Test", LastTransitionTime: metav1.Now(),
					}},
				}}
				return c.Status().Update(ctx, route)
			}, 5*time.Second, 50*time.Millisecond).Should(Succeed())
		}

		Eventually(reason, 20*time.Second, 50*time.Millisecond).Should(Equal(reasonParentNotAccepted))
		accept(metav1.ConditionTrue)
		Eventually(reason, 20*time.Second, 50*time.Millisecond).Should(Equal(reasonWorkloadNotReady))

		By("becoming Ready when the Deployment reports its pods, with no spec change")
		ready := func() string {
			got := &experimentalv1.Experiment{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(exp), got); err != nil {
				return err.Error()
			}
			cond := meta.FindStatusCondition(got.Status.Conditions, experimentalv1.ConditionReady)
			if cond == nil {
				return ""
			}
			return string(cond.Status) + " " + cond.Reason
		}
		reportPods := func(count int32) {
			GinkgoHelper()
			Eventually(func() error {
				dep := &appsv1.Deployment{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(exp), dep); err != nil {
					return err
				}
				dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation,
					Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: count}
				return c.Status().Update(ctx, dep)
			}, 5*time.Second, 50*time.Millisecond).Should(Succeed())
		}
		Eventually(ready, 20*time.Second, 50*time.Millisecond).Should(Equal("False PodsNotReady"))
		reportPods(1)
		Eventually(ready, 20*time.Second, 50*time.Millisecond).Should(Equal("True Ready"))
		Expect(reason()).To(Equal("TrafficReady"))
		reportPods(0)
		Eventually(ready, 20*time.Second, 50*time.Millisecond).Should(Equal("False PodsNotReady"))
		reportPods(1)
		Eventually(ready, 20*time.Second, 50*time.Millisecond).Should(Equal("True Ready"))

		By("losing the parent, when no retry is pending and only the watch can trigger a pass")
		accept(metav1.ConditionFalse)
		Eventually(reason, 20*time.Second, 50*time.Millisecond).Should(Equal(reasonParentNotAccepted))

		Eventually(ready, 20*time.Second, 50*time.Millisecond).Should(Equal("False PrerequisitesPending"))

		By("finding the Events on the Experiment")
		Eventually(func() ([]string, error) {
			list := &eventsv1.EventList{}
			if err := c.List(ctx, list, client.InNamespace(testNamespace)); err != nil {
				return nil, err
			}
			var got []string
			for _, e := range list.Items {
				if e.Regarding.Kind == "Experiment" && e.Regarding.Name == exp.Name {
					got = append(got, e.Type+" "+e.Reason)
				}
			}
			return got, nil
		}, 20*time.Second, 100*time.Millisecond).Should(ContainElements(
			"Warning ParentNotAccepted", "Normal TrafficReady"))
	})
})
