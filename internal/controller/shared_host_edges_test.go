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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// failEachCall runs act on a new fixture from setup once per API call that act
// makes, and fails that call. check then gets the error of act, and the fixture
// with a client that works again.
func failEachCall(t *testing.T, setup func() *sharedHost, act func(*sharedHost) error,
	check func(h *sharedHost, when string, err error)) {
	t.Helper()
	for n := 1; n <= 200; n++ {
		h := setup()
		failing := &failNth{Client: h.c, n: n}
		h.r.Client = failing
		err := act(h)
		h.r.Client = h.c
		if failing.n > 0 {
			if n == 1 {
				t.Fatal("no API call was made")
			}
			return // act made fewer than n calls.
		}
		check(h, fmt.Sprintf("after call %d (%s) failed", n, failing.what), err)
	}
	t.Fatal("the calls do not end")
}

// reconcileOne runs a pass of the named experiment and returns its error.
func (h *sharedHost) reconcileOne(name string) error {
	_, err := h.r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKey{Name: name, Namespace: testNamespace}})
	return err
}

// TestSweepSplittersIsRetried fails each call of the sweep that removes the
// splitters after a change to the gateway backend. The next sweep must finish,
// and an object that only carries the label must stay.
func TestSweepSplittersIsRetried(t *testing.T) {
	labelled := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "not-a-splitter", Namespace: testNamespace,
		Labels: map[string]string{labelSplitHost: "other"}}}
	setup := func() *sharedHost {
		h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
		h.share(splitA, splitB)
		if err := h.c.Create(context.Background(), labelled.DeepCopy()); err != nil {
			t.Fatal(err)
		}
		return h
	}
	sweep := func(h *sharedHost) error { return h.r.sweepSplitters(context.Background()) }
	failEachCall(t, setup, sweep, func(h *sharedHost, when string, err error) {
		if !errors.Is(err, errAPI) {
			t.Errorf("%s: sweep = %v, want the failure", when, err)
		}
		if err := sweep(h); err != nil {
			t.Fatalf("%s: second sweep = %v", when, err)
		}
		for _, obj := range splitterKinds() {
			if h.exists(obj, splitterNameFor(statusHost)) {
				t.Errorf("%s: %T of the splitter is left", when, obj)
			}
		}
		if !h.exists(&corev1.ConfigMap{}, labelled.Name) {
			t.Errorf("%s: an object that is not a splitter's was deleted", when)
		}
	})
}

// TestSharedHostChangesAreRetried fails each call of the passes that replace one
// canary Ingress by another. The next passes must finish the change, and at no
// time may two canaries exist, which newSharedHost checks. A pass that cannot
// read an experiment's pods takes it for one without a ready pod, so it may
// succeed, or take the splitter down for a moment.
func TestSharedHostChangesAreRetried(t *testing.T) {
	passB := func(h *sharedHost) error { return h.reconcileOne(splitB) }
	for _, stops := range []bool{false, true} {
		t.Run(fmt.Sprintf("other stopped=%t", stops), func(t *testing.T) {
			setup := func() *sharedHost {
				h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10))
				if stops {
					h.share(splitA, splitB)
					h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
					return h
				}
				h.try(splitA)
				h.try(splitB)
				h.setSplitterReady(1)
				return h
			}
			failEachCall(t, setup, passB, func(h *sharedHost, when string, err error) {
				var waits *trafficConfigError
				if err != nil && !errors.Is(err, errAPI) && !errors.As(err, &waits) {
					t.Errorf("%s: pass = %v, want the failure", when, err)
				}
				h.try(splitB)
				if stops {
					h.wantCanary(when, ingressNameFor(splitExperiment(splitB, statusHost, 10)), "10")
					return
				}
				h.try(splitA)
				h.setSplitterReady(1)
				h.wantReason(when, splitB, trafficReady)
				h.wantReason(when, splitA, trafficReady)
				h.wantCanary(when, splitterNameFor(statusHost), "15")
			})
		})
	}
}

// TestOverBudgetSplitIsRemovedAfterFailure checks that an experiment raised over
// the budget loses its canary even when the first attempt to delete it fails.
func TestOverBudgetSplitIsRemovedAfterFailure(t *testing.T) {
	fail := false
	exp := splitExperiment(splitA, statusHost, 5)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if fail {
				return errAPI
			}
			return c.Delete(ctx, obj, opts...)
		},
	}, readyWorkload(exp), productionIngressFor(testNamespace, statusHost, "/"))
	h := &sharedHost{f}
	h.wantReason("within the budget", splitA, trafficReady)
	h.wantCanary("within the budget", ingressNameFor(exp), "5")

	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(int32(50)) })
	fail = true
	if err := h.pass(); !errors.Is(err, errAPI) {
		t.Errorf("pass = %v, want the failed delete", err)
	}
	fail = false
	h.wantReason("over the budget", splitA, reasonHostBudgetExceeded)
	if got := canaries(t, h.c); len(got) != 0 {
		t.Errorf("canary Ingresses %v are left over the budget", got)
	}
}

// TestSharedHostServiceAddresses checks how the splitter reaches the Services of
// a shared host: an IPv6 address needs brackets, and a Service without an
// address cannot be used.
func TestSharedHostServiceAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, ip, reason, server string
	}{
		{"IPv6", "fd00::7", trafficReady, "server [fd00::7]:80;"},
		{"headless", corev1.ClusterIPNone, reasonTrafficConfigError, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := splitExperiment(splitB, statusHost, 10)
			h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), b)
			h.share(splitA, splitB)
			svc := &corev1.Service{}
			if err := h.c.Get(context.Background(), client.ObjectKey{Name: serviceNameFor(b), Namespace: testNamespace}, svc); err != nil {
				t.Fatal(err)
			}
			svc.Spec.ClusterIP = tc.ip
			if err := h.c.Update(context.Background(), svc); err != nil {
				t.Fatal(err)
			}
			h.wantReason(tc.name, splitA, tc.reason)
			if tc.server == "" {
				return
			}
			config := &corev1.ConfigMap{}
			if err := h.c.Get(context.Background(), client.ObjectKey{Name: splitterNameFor(statusHost), Namespace: testNamespace}, config); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(config.Data[splitterConfigKey], tc.server) {
				t.Errorf("the configuration lacks %q:\n%s", tc.server, config.Data[splitterConfigKey])
			}
		})
	}
}

// TestSharedHostMissingService checks that an experiment whose Service is gone
// is left out of the split, and is back once its own pass created the Service.
func TestSharedHostMissingService(t *testing.T) {
	a, b := splitExperiment(splitA, statusHost, 5), splitExperiment(splitB, statusHost, 10)
	h := newSharedHost(t, a, b)
	h.share(splitA, splitB)
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: serviceNameFor(a), Namespace: testNamespace}}
	if err := h.c.Delete(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
	h.wantReason("without the other Service", splitB, trafficReady)
	h.wantCanary("without the other Service", ingressNameFor(b), "10")

	h.share(splitA, splitB)
	h.wantCanary("with both Services", splitterNameFor(statusHost), "15")
}

// TestSplitWithoutHostLeavesSplitter checks that the router takes an experiment
// whose host was removed off the splitter, and the other keeps its share.
func TestSplitWithoutHostLeavesSplitter(t *testing.T) {
	b := splitExperiment(splitB, statusHost, 10)
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 5), b)
	h.share(splitA, splitB)
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Host = nil })
	router := &nginxRouter{r: h.r}
	failing := &failNth{Client: h.c, n: 2} // The first call reads the workload.
	h.r.Client = failing
	if err := router.ReconcileSplit(context.Background(), h.stored()); !errors.Is(err, errAPI) {
		t.Errorf("pass with a failed %s = %v, want the failure", failing.what, err)
	}
	h.r.Client = h.c
	var noIngress *trafficConfigError
	if err := router.ReconcileSplit(context.Background(), h.stored()); err != nil && !errors.As(err, &noIngress) {
		t.Fatal(err)
	}
	h.wantCanary("after the host was removed", ingressNameFor(b), "10")
}

// TestRouteOverAllocated checks that splits over 100% leave a route unchanged.
func TestRouteOverAllocated(t *testing.T) {
	route := prodRoute(statusRoute, statusHost, "")
	before := route.DeepCopy()
	err := applySplits(route, []routeSplit{{Experiment: splitA, Percent: 60}, {Experiment: splitB, Percent: 50}})
	if !isConfigError(err) || !strings.Contains(err.Error(), "110%") {
		t.Errorf("err = %v, want a configuration error with the total", err)
	}
	if got, want := len(route.Spec.Rules[0].BackendRefs), len(before.Spec.Rules[0].BackendRefs); got != want {
		t.Errorf("the route has %d backends, want %d as before", got, want)
	}
}

// TestHostBudgetWithoutRoutes checks the budget under the gateway backend when
// the cluster does not serve HTTPRoute, and that another error is returned.
func TestHostBudgetWithoutRoutes(t *testing.T) {
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: gatewayv1.GroupName, Kind: httpRouteKind}}
	for _, listErr := range []error{noMatch, errAPI} {
		c := failureClient(t, interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return listErr },
		})
		r := gatewayReconciler(c)
		r.HostTrafficPercent = new(int32(15))
		got, err := (&gatewayRouter{r: r}).hostLimit(context.Background(), testNamespace, statusHost)
		if listErr == errAPI {
			if !errors.Is(err, errAPI) {
				t.Errorf("err = %v, want the list error", err)
			}
		} else if err != nil || got.percent != 15 {
			t.Errorf("limit = %+v, %v; want the default of 15", got, err)
		}
	}
}

// TestNoExperimentsRecorded checks objects that record no experiment.
func TestNoExperimentsRecorded(t *testing.T) {
	if got := (&splitRecord{}).experiments(); got != nil {
		t.Errorf("an empty record names %v", got)
	}
	splitter := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{labelSplitHost: "h"}}}
	if got := experimentsForSplitter(context.Background(), splitter); got != nil {
		t.Errorf("a splitter without members maps to %v", got)
	}
}

// TestHeldShareIgnoresInvalidStatus checks that the share in effect counts for a
// routed experiment, and the one in its spec when the status holds no percentage.
// The last value does not fit an int32, and a negative share would free budget
// that is in use.
func TestHeldShareIgnoresInvalidStatus(t *testing.T) {
	for serving, want := range map[string]int32{
		"5%": 5, "0%": 0, "100%": 100, "": 10, "101%": 10, "-1%": 10, "4294967295%": 10,
	} {
		exp := splitExperiment(splitA, statusHost, 10)
		meta.SetStatusCondition(&exp.Status.Conditions, metav1.Condition{
			Type: experimentalv1.ConditionTrafficRouted, Status: metav1.ConditionTrue, Reason: trafficReady})
		exp.Status.TrafficServing = serving
		if got := heldShare(exp); got != want {
			t.Errorf("trafficServing %q: share = %d, want %d", serving, got, want)
		}
	}
}

// setSplitterRollout sets how many of the splitter's running pods have its
// current configuration.
func (h *sharedHost) setSplitterRollout(updated, running int32) {
	h.t.Helper()
	dep := h.splitter()
	dep.Status.ObservedGeneration = dep.Generation
	dep.Status.UpdatedReplicas, dep.Status.Replicas, dep.Status.ReadyReplicas = updated, running, running
	if err := h.c.Status().Update(context.Background(), dep); err != nil {
		h.t.Fatal(err)
	}
}

// TestSharedHostWaitsForRollout checks that no experiment gets more than its
// share from splitter pods that do not know a new one yet: the canary weight
// does not rise while such pods run, but it falls at once.
func TestSharedHostWaitsForRollout(t *testing.T) {
	shared := splitterNameFor(statusHost)
	h := newSharedHost(t, splitExperiment(splitA, statusHost, 4), splitExperiment(splitB, statusHost, 6),
		splitExperiment(splitC, statusHost, 10))
	h.share(splitA, splitB)
	h.wantCanary("two experiments", shared, "10")

	h.setSplitterRollout(1, 3)
	for range 2 {
		got := h.wantReason("rolling out", splitC, reasonSplitterNotReady)
		if got.Status.Phase != experimentalv1.PhasePending || !strings.Contains(got.Status.Message, "rolling out") {
			t.Errorf("phase %s, message %q; want Pending with the rollout", got.Status.Phase, got.Status.Message)
		}
		h.wantReason("rolling out", splitA, trafficReady)
		h.wantReason("rolling out", splitB, trafficReady)
		h.wantCanary("rolling out", shared, "10")
	}
	h.setSplitterRollout(2, 2)
	h.wantReason("rolled out", splitC, trafficReady)
	h.wantCanary("rolled out", shared, "20")

	h.setSplitterRollout(1, 3)
	h.change(splitC, func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	h.try(splitC)
	h.wantCanary("after one left", shared, "10")
}

// TestSharedHostFirstRollout checks that a splitter whose first pods come up
// with an outdated configuration gets no traffic until they are gone.
func TestSharedHostFirstRollout(t *testing.T) {
	a := splitExperiment(splitA, statusHost, 5)
	h := newSharedHost(t, a, splitExperiment(splitB, statusHost, 10))
	h.try(splitA)
	h.try(splitB)
	h.setSplitterRollout(0, 1)
	h.wantReason("outdated pods", splitB, reasonSplitterNotReady)
	h.wantReason("outdated pods", splitA, trafficReady)
	h.wantCanary("outdated pods", ingressNameFor(a), "5")
	h.setSplitterRollout(2, 2)
	h.wantReason("rolled out", splitB, trafficReady)
	h.wantCanary("rolled out", splitterNameFor(statusHost), "15")
}
