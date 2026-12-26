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
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// failPatchOf returns a Patch hook that fails with err on Experiments while
// *on is set.
func failPatchOf(on *bool, err error) func(context.Context, client.WithWatch, client.Object,
	client.Patch, ...client.PatchOption) error {
	return func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch,
		opts ...client.PatchOption) error {
		if _, ok := obj.(*experimentalv1.Experiment); ok && *on {
			return err
		}
		return c.Patch(ctx, obj, patch, opts...)
	}
}

func TestFailedFinalizerAddIsRetried(t *testing.T) {
	failing := true
	exp := splitExperiment("experiment-dyn-add-fail", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp,
		interceptor.Funcs{Patch: failPatchOf(&failing, errAPI)}, readyWorkload(exp))
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the patch error", err)
	}
	if got := f.weights(); len(got) != 1 {
		t.Errorf("weights = %v, want no split before the finalizer is stored", got)
	}
}

func TestFailedFinalizerRemovalIsRetried(t *testing.T) {
	failing := false
	patchErr := errAPI
	exp := splitExperiment("experiment-dyn-remove-fail", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch,
			opts ...client.PatchOption) error {
			return failPatchOf(&failing, patchErr)(ctx, c, obj, patch, opts...)
		},
	}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Delete(context.Background(), f.stored()); err != nil {
		t.Fatal(err)
	}
	failing = true
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the patch error", err)
	}
	// An experiment that went while the finalizer was removed needs
	// nothing more.
	patchErr = apierrors.NewNotFound(schema.GroupResource{Resource: "experiments"}, f.key.Name)
	if err := f.pass(); err != nil {
		t.Errorf("pass with the experiment gone = %v, want nil", err)
	}
}

func TestClusterNameReadErrorRetriesReconcile(t *testing.T) {
	t.Setenv("CLUSTER_NAME", "")
	exp := splitExperiment("experiment-dyn-name-retry", statusHost, 10)
	exp.Spec.TargetClusters = []string{otherCluster}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
			opts ...client.GetOption) error {
			if key.Name == clusterInfoConfigMap {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want the cluster name read error", err)
	}
}

func TestClusterNameFromConfigMap(t *testing.T) {
	t.Setenv("CLUSTER_NAME", "")
	info := func(data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: clusterInfoConfigMap, Namespace: "expo-system"},
			Data:       data,
		}
	}
	for _, tc := range []struct {
		data map[string]string
		want string
	}{
		{map[string]string{"cluster-name": otherCluster}, otherCluster},
		{map[string]string{"region": "eu"}, defaultClusterName},
	} {
		c := failureClient(t, interceptor.Funcs{}, info(tc.data))
		if name, err := clusterNameOf(context.Background(), c); err != nil || name != tc.want {
			t.Errorf("clusterNameOf(%v) = %q, %v; want %q", tc.data, name, err, tc.want)
		}
	}
}

func TestWithdrawReturnsFailedRouteCleanup(t *testing.T) {
	experimentalv1.SetAllowedImageRegistries([]string{"registry.example.com/team"})
	t.Cleanup(func() { experimentalv1.SetAllowedImageRegistries(nil) })
	exp := splitExperiment("experiment-dyn-withdraw-fail", statusHost, 10)
	exp.Spec.Image = new("evil.example.com/app:1")
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*gatewayv1.HTTPRouteList); ok {
				return errAPI
			}
			return c.List(ctx, list, opts...)
		},
	})
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want the route list error", err)
	}
}

// pooledFixture runs an all-mode experiment of the given workload type until
// its workload exists, then removes its baseline pods, so the next pass finds
// the spec invalid. deleteErr fails the delete of the workload.
func pooledFixture(t *testing.T, name string, workload experimentalv1.WorkloadType,
	deleteErr *error) *safetyFixture {
	t.Helper()
	selector := map[string]string{testLabelKey: name}
	exp := splitExperiment(name, statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeAll
	exp.Spec.WorkloadType = workload
	exp.Spec.BaselineSelector = selector
	baseline := newBaselinePod(name+"-0", selector)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*corev1.Pod); !ok && *deleteErr != nil {
				return *deleteErr
			}
			return c.Delete(ctx, obj, opts...)
		},
	}, baseline)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Delete(context.Background(), baseline); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSpecErrorRemovesPooledStatefulSet(t *testing.T) {
	var deleteErr error
	f := pooledFixture(t, "experiment-dyn-pooled-sts", experimentalv1.WorkloadTypeStatefulSet, &deleteErr)
	if !f.exists(&appsv1.StatefulSet{}, f.key.Name) {
		t.Fatal("no StatefulSet for the all-mode experiment")
	}
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if f.exists(&appsv1.StatefulSet{}, f.key.Name) {
		t.Error("the StatefulSet in the production pool was kept")
	}
}

func TestFailedPooledWorkloadDeleteIsRetried(t *testing.T) {
	var deleteErr error
	f := pooledFixture(t, "experiment-dyn-pooled-fail", experimentalv1.WorkloadTypeDeployment, &deleteErr)
	deleteErr = errAPI
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want the workload delete error", err)
	}
}

func TestNginxRouterReturnsFailedCleanupWhileNotReady(t *testing.T) {
	c := failureClient(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
			opts ...client.GetOption) error {
			if _, ok := obj.(*networkingv1.Ingress); ok {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendNginx,
		podsReady: func(context.Context, *experimentalv1.Experiment) bool { return false }}
	exp := splitExperiment("experiment-dyn-canary-read", statusHost, 10)
	if err := (&nginxRouter{r: r}).ReconcileSplit(context.Background(), exp); !errors.Is(err, errAPI) {
		t.Errorf("ReconcileSplit = %v, want the Ingress read error", err)
	}
}

func TestSweepReturnsWriteErrors(t *testing.T) {
	ctx := context.Background()
	exp := splitExperiment("experiment-dyn-sweep-fail", statusHost, 10)
	exp.UID = "sweep-fail"
	canary := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{
		Name: ingressNameFor(exp), Namespace: testNamespace, Labels: ownedLabels(exp),
	}}
	if err := controllerutil.SetControllerReference(exp, canary, statusScheme(t)); err != nil {
		t.Fatal(err)
	}
	failing := false
	c := failureClient(t, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errAPI
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*gatewayv1.HTTPRoute); ok && failing {
				return errAPI
			}
			return c.Update(ctx, obj, opts...)
		},
	}, append(groupRoutes(), canary, readyWorkload(groupedExperiment(exp.Name, movedHost)))...)

	gw := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendGateway}
	if err := gw.sweepOtherBackend(ctx); !errors.Is(err, errAPI) {
		t.Errorf("gateway sweep = %v, want the Ingress delete error", err)
	}

	if err := gatewayReconciler(c).trafficRouter().ReconcileSplit(ctx, groupedExperiment(exp.Name, movedHost)); err != nil {
		t.Fatal(err)
	}
	failing = true
	nginx := &ExperimentReconciler{Client: c, Scheme: c.Scheme(), TrafficBackend: TrafficBackendNginx}
	if err := nginx.sweepOtherBackend(ctx); !errors.Is(err, errAPI) {
		t.Errorf("nginx sweep = %v, want the route write error", err)
	}
}

func TestParentProgrammedNeedsAcceptedParent(t *testing.T) {
	c := failureClient(t, interceptor.Funcs{})
	route := prodRoute(statusRoute, statusHost, "")
	route.Status.Parents[0].Conditions[0].Status = metav1.ConditionFalse
	g := &gatewayRouter{r: &ExperimentReconciler{Client: c, Scheme: c.Scheme()}}
	if ok, err := g.parentProgrammed(context.Background(), route); ok || err != nil {
		t.Errorf("parentProgrammed = %v, %v; want false for a route no parent accepts", ok, err)
	}
}

func TestExperimentsForGatewayEdgeCases(t *testing.T) {
	ctx := context.Background()
	c := failureClient(t, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errAPI
		},
	})
	r := &ExperimentReconciler{Client: c, Scheme: c.Scheme()}
	if got := r.experimentsForGateway(ctx, &corev1.Service{}); got != nil {
		t.Errorf("requests for a non-Gateway = %v, want none", got)
	}
	if got := r.experimentsForGateway(ctx, gatewayFor(metav1.ConditionTrue)); got != nil {
		t.Errorf("requests when routes cannot be listed = %v, want none", got)
	}

	route := prodRoute(statusRoute, statusHost, "")
	shared := gatewayv1.Namespace("infra")
	route.Spec.ParentRefs[0].Namespace = &shared
	gw := &gatewayv1.Gateway{ObjectMeta: metav1.ObjectMeta{Name: testGateway, Namespace: string(shared)}}
	if !routeParentsGateway(route, gw) {
		t.Error("a parentRef with a namespace does not match the Gateway there")
	}
	if routeParentsGateway(route, gatewayFor(metav1.ConditionTrue)) {
		t.Error("a parentRef with a namespace matches a Gateway in the route's namespace")
	}
}

// setupManager stands in for the manager in SetupWithManager tests. Calls
// other than Add and GetRESTMapper panic.
type setupManager struct {
	manager.Manager
	addErr error
	mapper meta.RESTMapper
}

func (m *setupManager) Add(manager.Runnable) error     { return m.addErr }
func (m *setupManager) GetRESTMapper() meta.RESTMapper { return m.mapper }

// failingMapper fails every mapping with errAPI.
type failingMapper struct{ meta.RESTMapper }

func (failingMapper) RESTMapping(schema.GroupKind, ...string) (*meta.RESTMapping, error) {
	return nil, errAPI
}

func TestSetupWithManagerErrors(t *testing.T) {
	r := &ExperimentReconciler{TrafficBackend: TrafficBackendGateway}
	if err := r.SetupWithManager(&setupManager{addErr: errAPI}); !errors.Is(err, errAPI) {
		t.Errorf("SetupWithManager = %v, want the Add error", err)
	}
	if err := r.SetupWithManager(&setupManager{mapper: failingMapper{}}); !errors.Is(err, errAPI) {
		t.Errorf("SetupWithManager = %v, want the mapping error", err)
	}
	served, err := gatewayKindServed(&setupManager{mapper: meta.NewDefaultRESTMapper(nil)})
	if served || err != nil {
		t.Errorf("gatewayKindServed without the kind = %v, %v; want false", served, err)
	}
}
