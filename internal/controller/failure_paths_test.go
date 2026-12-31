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
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var errAPI = errors.New("API server unavailable")

// failureClient is a fake client whose calls fail when the matching hook
// returns an error. A nil hook never fails.
func failureClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	objs = append(withReadyWorkloads(objs), gatewayFor(metav1.ConditionTrue))
	return fake.NewClientBuilder().WithScheme(statusScheme(t)).WithObjects(objs...).
		WithStatusSubresource(append(workloadStatusKinds(), &experimentalv1.Experiment{})...).
		WithInterceptorFuncs(funcs).Build()
}

// prodRoute returns a route for host that is not stored yet.
func prodRoute(name, host, role string) *gatewayv1.HTTPRoute {
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: testParentRefs(),
			Hostnames:       []gatewayv1.Hostname{gatewayv1.Hostname(host)},
			Rules:           []gatewayv1.HTTPRouteRule{pathRule("/", prodRef("prod", nil))},
		},
	}
	if role != "" {
		route.Annotations = map[string]string{annotationTagRole: role}
	}
	if role == tagRoleEdge {
		route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{refStripFilter()}
	}
	route.Status.Parents = []gatewayv1.RouteParentStatus{{
		ParentRef: route.Spec.ParentRefs[0],
		Conditions: []metav1.Condition{{
			Type: string(gatewayv1.RouteConditionAccepted), Status: metav1.ConditionTrue,
		}},
	}}
	return route
}

func gatewayReconciler(c client.Client) *ExperimentReconciler {
	return &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendGateway,
		GroupEdgeIsolation: true}
}

func storedRoute(t *testing.T, c client.Client, name string) *gatewayv1.HTTPRoute {
	t.Helper()
	route := &gatewayv1.HTTPRoute{}
	if err := c.Get(context.Background(), client.ObjectKey{Name: name, Namespace: testNamespace}, route); err != nil {
		t.Fatal(err)
	}
	return route
}

// TestCleanupStopsAtFailedDelete checks that a failed delete is returned, so
// the pass is retried, and that the Service outlives routing that still sends
// traffic to it.
func TestCleanupStopsAtFailedDelete(t *testing.T) {
	for _, tc := range []struct {
		workload experimentalv1.WorkloadType
		failing  string // Go type of the object whose delete fails.
	}{
		{experimentalv1.WorkloadTypeDeployment, "*v1.Deployment"},
		{experimentalv1.WorkloadTypeStatefulSet, "*v1.StatefulSet"},
		{experimentalv1.WorkloadTypeDeployment, "*v1.ConfigMap"},
		{experimentalv1.WorkloadTypeDeployment, "*v1.Ingress"},
		{experimentalv1.WorkloadTypeDeployment, "*v1.Service"},
	} {
		t.Run(tc.failing, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-cleanup", statusHost, 10)
			exp.UID = "cleanup"
			exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
			exp.Spec.WorkloadType = tc.workload
			fail := true
			c := failureClient(t, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if fail && fmt.Sprintf("%T", obj) == tc.failing {
						return errAPI
					}
					return c.Delete(ctx, obj, opts...)
				},
			}, exp)
			r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}
			req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exp)}
			if _, err := r.Reconcile(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(context.Background(), req.NamespacedName, exp); err != nil {
				t.Fatal(err)
			}
			exp.Spec.Enabled = new(false)
			if err := c.Update(context.Background(), exp); err != nil {
				t.Fatal(err)
			}

			if _, err := r.Reconcile(context.Background(), req); !errors.Is(err, errAPI) {
				t.Fatalf("Reconcile error = %v, want %v", err, errAPI)
			}
			svcKey := client.ObjectKey{Name: serviceNameFor(exp), Namespace: exp.Namespace}
			if err := c.Get(context.Background(), svcKey, &corev1.Service{}); err != nil {
				t.Fatalf("Service after a failed cleanup: %v, want it kept", err)
			}

			fail = false
			if _, err := r.Reconcile(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(context.Background(), svcKey, &corev1.Service{}); !apierrors.IsNotFound(err) {
				t.Fatalf("Service after the retry: %v, want it deleted", err)
			}
		})
	}
}

func TestDeletedExperimentRetriesFailedRouteCleanup(t *testing.T) {
	router := &recordingRouter{err: errAPI}
	c := failureClient(t, interceptor.Funcs{})
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), Router: router}
	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "experiment-dyn-gone", Namespace: testNamespace}}
	if _, err := r.Reconcile(context.Background(), req); !errors.Is(err, errAPI) {
		t.Fatalf("Reconcile error = %v, want %v, so the route is restored on a retry", err, errAPI)
	}
}

func TestLeavingSplitModeReportsFailedCleanup(t *testing.T) {
	exp := splitExperiment("experiment-dyn-leave", statusHost, 10)
	exp.UID = "leave"
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	c := failureClient(t, interceptor.Funcs{}, exp)
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), Router: &recordingRouter{err: errAPI}}

	if err := r.reconcileResources(context.Background(), exp, nil); !errors.Is(err, errAPI) {
		t.Fatalf("reconcileResources = %v, want %v", err, errAPI)
	}
	cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "TrafficError" {
		t.Fatalf("TrafficRouted = %+v, want False/TrafficError while the host is still weighted", cond)
	}
}

func TestTTLDisableIsRetriedWhenUpdateFails(t *testing.T) {
	exp := splitExperiment("experiment-dyn-ttl-fail", statusHost, 10)
	exp.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	exp.Spec.TTL = new("1h")
	c := failureClient(t, interceptor.Funcs{
		SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch,
			...client.SubResourcePatchOption) error {
			return errAPI
		},
	}, exp)
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}

	handled, err := r.handleTTLExpiration(context.Background(), exp)
	if !handled || !errors.Is(err, errAPI) {
		t.Fatalf("handleTTLExpiration = %v, %v; want the update error", handled, err)
	}
	if exp.Status.Phase == experimentalv1.PhaseDisabled {
		t.Fatal("the phase is Disabled although the experiment was not disabled")
	}
}

func TestStatefulSetCopiesBaselinePod(t *testing.T) {
	exp := splitExperiment("experiment-dyn-sts", statusHost, 10)
	exp.UID = "sts"
	exp.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet
	exp.Spec.Image = new("registry.example.com/app:branch")
	exp.Spec.BaselineSelector = map[string]string{"tier": "stable"}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "prod-0", Namespace: testNamespace, Labels: exp.Spec.BaselineSelector},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main-app", Image: "registry.example.com/app:stable", Env: []corev1.EnvVar{{Name: "REGION", Value: "west"}},
		}}},
	}
	c := failureClient(t, interceptor.Funcs{}, exp, pod)
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}
	if err := r.reconcileWorkload(context.Background(), exp, []corev1.Pod{*pod}); err != nil {
		t.Fatal(err)
	}
	sts := &appsv1.StatefulSet{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(exp), sts); err != nil {
		t.Fatal(err)
	}
	got := sts.Spec.Template.Spec.Containers
	if len(got) != 1 || got[0].Name != "main-app" || got[0].Image != *exp.Spec.Image ||
		len(got[0].Env) == 0 || got[0].Env[0].Value != "west" {
		t.Fatalf("containers = %+v, want production's with the experiment image", got)
	}
}

func TestUnknownWorkloadAndTrafficMode(t *testing.T) {
	exp := splitExperiment("experiment-dyn-unknown", statusHost, 10)
	exp.Spec.WorkloadType = "CronJob"
	r := &ExperimentReconciler{}
	if err := r.reconcileWorkload(context.Background(), exp, nil); err == nil || !strings.Contains(err.Error(), "CronJob") {
		t.Errorf("reconcileWorkload = %v, want an error naming the type", err)
	}
	if err := r.reconcileTraffic(context.Background(), exp, "mirror"); err == nil || !strings.Contains(err.Error(), "mirror") {
		t.Errorf("reconcileTraffic = %v, want an error naming the mode", err)
	}
}

func TestGatewaySplitNeedsHost(t *testing.T) {
	exp := splitExperiment("experiment-dyn-no-host", "", 10)
	err := (&gatewayRouter{r: &ExperimentReconciler{}}).ReconcileSplit(context.Background(), exp)
	if !isConfigError(err) || !strings.Contains(err.Error(), "spec.host") {
		t.Fatalf("err = %v, want a configuration error naming spec.host", err)
	}
}

func TestApplySplitRefusesFullRule(t *testing.T) {
	refs := make([]gatewayv1.HTTPBackendRef, maxRuleBackends)
	for i := range refs {
		refs[i] = prodRef(fmt.Sprintf("prod-%d", i), nil)
	}
	route := &gatewayv1.HTTPRoute{Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{pathRule("/", refs...)}}}
	err := applySplit(route, splitExperiment("experiment-dyn-full", statusHost, 10))
	if !isConfigError(err) || !strings.Contains(err.Error(), "already has 16 backends") {
		t.Fatalf("err = %v, want a configuration error with the backend limit", err)
	}
}

// TestRouteUpdateRetriesOnConflict checks that a conflicting write is applied
// to the route as the other writer left it.
func TestRouteUpdateRetriesOnConflict(t *testing.T) {
	exp := splitExperiment("experiment-dyn-conflict", statusHost, 10)
	conflicts := 1
	c := failureClient(t, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if conflicts > 0 {
				conflicts--
				other := &gatewayv1.HTTPRoute{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(obj), other); err != nil {
					return err
				}
				other.Labels = map[string]string{"owner": "platform"}
				if err := c.Update(ctx, other); err != nil {
					return err
				}
			}
			return c.Update(ctx, obj, opts...)
		},
	}, prodRoute(statusRoute, statusHost, ""), readyWorkload(exp))
	if err := gatewayReconciler(c).trafficRouter().ReconcileSplit(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	route := storedRoute(t, c, statusRoute)
	if route.Labels["owner"] != "platform" {
		t.Error("the other writer's change is lost")
	}
	if got := ruleWeights(route.Spec.Rules[0]); len(got) != 2 || got[0] != 90 || got[1] != 10 {
		t.Errorf("weights = %v, want 90 and 10", got)
	}
}

func TestRouteUpdateReturnsFailedReread(t *testing.T) {
	c := failureClient(t, interceptor.Funcs{
		Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
			return apierrors.NewConflict(schema.GroupResource{Resource: httpRouteResource}, obj.GetName(), nil)
		},
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errAPI
		},
	}, prodRoute(statusRoute, statusHost, ""))
	err := gatewayReconciler(c).trafficRouter().ReconcileSplit(context.Background(),
		splitExperiment("experiment-dyn-reread", statusHost, 10))
	if !errors.Is(err, errAPI) || errorReason(err) != "" {
		t.Fatalf("err = %v, want the API error and no configuration reason", err)
	}
}

func groupedExperiment(name, host string) *experimentalv1.Experiment {
	exp := splitExperiment(name, host, 10)
	exp.Spec.ExperimentGroup = new("checkout-v2")
	return exp
}

const movedHost = "moved.example.com"

// groupRoutes returns the edge and internal routes of the old and new host.
func groupRoutes() []client.Object {
	return []client.Object{
		prodRoute("old-edge", statusHost, tagRoleEdge), prodRoute("old-internal", statusHost, tagRoleInternal),
		prodRoute("new-edge", movedHost, tagRoleEdge), prodRoute("new-internal", movedHost, tagRoleInternal),
	}
}

func TestGroupedExperimentMovesBetweenHosts(t *testing.T) {
	exp := groupedExperiment("experiment-dyn-move", statusHost)
	c := failureClient(t, interceptor.Funcs{}, append(groupRoutes(), readyWorkload(exp))...)
	router := gatewayReconciler(c).trafficRouter()
	if err := router.ReconcileSplit(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	exp.Spec.Host = new(movedHost)
	if err := router.ReconcileSplit(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	if weightedBy(storedRoute(t, c, "old-edge"), exp) || hasTagRules(storedRoute(t, c, "old-internal"), exp) {
		t.Error("the routes of the old host still carry the experiment")
	}
	if !weightedBy(storedRoute(t, c, "new-edge"), exp) || !hasTagRules(storedRoute(t, c, "new-internal"), exp) {
		t.Error("the routes of the new host do not carry the experiment")
	}
}

// TestRouteWriteFailuresAreReturned fails the write of one route at a time, on
// a host change and on cleanup. Each error must reach the caller, so the pass
// is retried, and the retry must finish the work.
func TestRouteWriteFailuresAreReturned(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		failing string
		cleanup bool
	}{
		{"old-edge", false}, {"old-internal", false}, {"new-edge", false}, {"new-internal", false},
		{"old-edge", true}, {"old-internal", true},
	} {
		t.Run(fmt.Sprintf("%s cleanup=%v", tc.failing, tc.cleanup), func(t *testing.T) {
			fail := false
			exp := groupedExperiment("experiment-dyn-write", statusHost)
			c := failureClient(t, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if fail && obj.GetName() == tc.failing {
						return errAPI
					}
					return c.Update(ctx, obj, opts...)
				},
			}, append(groupRoutes(), readyWorkload(exp))...)
			router := gatewayReconciler(c).trafficRouter()
			if err := router.ReconcileSplit(ctx, exp); err != nil {
				t.Fatal(err)
			}
			step := func() error { return router.CleanupSplit(ctx, exp) }
			if !tc.cleanup {
				exp.Spec.Host = new(movedHost)
				step = func() error { return router.ReconcileSplit(ctx, exp) }
			}

			fail = true
			if err := step(); !errors.Is(err, errAPI) {
				t.Fatalf("err = %v, want %v", err, errAPI)
			}
			fail = false
			if err := step(); err != nil {
				t.Fatal(err)
			}
			if weightedBy(storedRoute(t, c, "old-edge"), exp) || hasTagRules(storedRoute(t, c, "old-internal"), exp) {
				t.Error("the old routes still carry the experiment after the retry")
			}
		})
	}
}

func TestCleanupSplitListFailures(t *testing.T) {
	exp := splitExperiment("experiment-dyn-list", statusHost, 10)
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"kind not served", &meta.NoKindMatchError{GroupKind: schema.GroupKind{Kind: "HTTPRoute"}}, nil},
		{"API failure", errAPI, errAPI},
	} {
		c := failureClient(t, interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return tc.err },
		})
		if err := gatewayReconciler(c).trafficRouter().CleanupSplit(context.Background(), exp); !errors.Is(err, tc.want) {
			t.Errorf("%s: CleanupSplit = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestBaselineFailuresAreReported(t *testing.T) {
	ctx := context.Background()
	exp := splitExperiment("experiment-dyn-baseline", statusHost, 10)
	exp.Spec.BaselineSelector = map[string]string{"tier": "stable"}

	broken := &ExperimentReconciler{Client: failureClient(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return errAPI },
	})}
	if _, err := broken.validateBaselineSelector(ctx, exp); !errors.Is(err, errAPI) {
		t.Errorf("validateBaselineSelector = %v, want %v", err, errAPI)
	}
}

// TestFailedPassReportsItsOwnError checks that a pass whose status write fails
// as well returns the error that stopped it, and logs the one of the write.
func TestFailedPassReportsItsOwnError(t *testing.T) {
	errStatus := errors.New("status write refused")
	exp := splitExperiment("experiment-dyn-two-errors", statusHost, 10)
	c := failureClient(t, interceptor.Funcs{
		Apply: func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error {
			return errAPI
		},
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object,
			...client.SubResourceUpdateOption) error {
			return errStatus
		},
	}, exp)
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}
	var logged bytes.Buffer
	ctx := logf.IntoContext(context.Background(), zap.New(zap.WriteTo(&logged)))

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exp)})
	if !errors.Is(err, errAPI) || errors.Is(err, errStatus) {
		t.Errorf("Reconcile error = %v, want only %v", err, errAPI)
	}
	if !strings.Contains(logged.String(), errStatus.Error()) {
		t.Errorf("log = %q, want the failed status write in it", logged.String())
	}
}
