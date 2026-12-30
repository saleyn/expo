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
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus/testutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func externalExperiment(name string, percent int32) *experimentalv1.Experiment {
	exp := splitExperiment(name, statusHost, percent)
	exp.Spec.Router = experimentalv1.RouterExternal
	return exp
}

func setRouter(router experimentalv1.Router) func(*experimentalv1.Experiment) {
	return func(e *experimentalv1.Experiment) { e.Spec.Router = router }
}

func setPercent(percent int32) func(*experimentalv1.Experiment) {
	return func(e *experimentalv1.Experiment) { e.Spec.TrafficPercent = new(percent) }
}

func disable(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) }
func enable(e *experimentalv1.Experiment)  { e.Spec.Enabled = new(true) }

// testClock is a clock that a test moves.
type testClock struct{ time.Time }

func (c *testClock) pass(d time.Duration) { c.Time = c.Add(d) }

// useClock gives the reconciler of h a clock that starts at a whole second.
func (h *sharedHost) useClock() *testClock {
	clock := &testClock{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	h.r.now = func() time.Time { return clock.Time }
	return clock
}

// service returns the Service of the named experiment, or nil.
func (h *sharedHost) service(name string) *corev1.Service {
	h.t.Helper()
	svc := &corev1.Service{}
	if !h.exists(svc, name+"-svc") {
		return nil
	}
	return svc
}

// wantShare checks what the Service of the named experiment publishes.
func (h *sharedHost) wantShare(when, name, share, withdrawnAt string) {
	h.t.Helper()
	svc := h.service(name)
	if svc == nil {
		h.t.Fatalf("%s: %s has no Service", when, name)
	}
	if svc.Labels[labelRouter] != TrafficBackendExternal || svc.Annotations[annotationHost] != statusHost {
		h.t.Errorf("%s: labels %v, annotations %v lack the router or the host", when, svc.Labels, svc.Annotations)
	}
	if got := svc.Annotations[annotationTrafficPercent]; got != share {
		h.t.Errorf("%s: published share = %q, want %q", when, got, share)
	}
	if got := svc.Annotations[annotationWithdrawnAt]; got != withdrawnAt {
		h.t.Errorf("%s: withdrawn at %q, want %q", when, got, withdrawnAt)
	}
	if svc.Spec.Selector[experimentNameLabelKey] != name || svc.Spec.Ports[0].TargetPort.IntValue() != defaultContainerPort {
		h.t.Errorf("%s: the Service no longer selects the pods: %+v", when, svc.Spec)
	}
}

// wantNoShare checks that nothing of the contract is on the Service of the
// first experiment.
func (h *sharedHost) wantNoShare(when string) {
	h.t.Helper()
	svc := h.service(h.key.Name)
	if svc == nil {
		h.t.Fatalf("%s: %s has no Service", when, h.key.Name)
	}
	for _, key := range []string{labelRouter, annotationHost, annotationTrafficPercent, annotationWithdrawnAt} {
		if svc.Labels[key] != "" || svc.Annotations[key] != "" {
			h.t.Errorf("%s: the Service still has %s", when, key)
		}
	}
}

// wait runs a pass of the first experiment and returns when it asks to be
// called again.
func (h *sharedHost) wait() time.Duration {
	h.t.Helper()
	result, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.key})
	if err != nil {
		h.t.Fatal(err)
	}
	return result.RequeueAfter
}

// onBothBackends runs test on the nginx and on the gateway backend.
func onBothBackends(t *testing.T, test func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost)) {
	t.Run(TrafficBackendNginx, func(t *testing.T) {
		test(t, func(exps ...*experimentalv1.Experiment) *sharedHost { return newSharedHost(t, exps...) })
	})
	t.Run(TrafficBackendGateway, func(t *testing.T) {
		test(t, func(exps ...*experimentalv1.Experiment) *sharedHost { return newStickyRoute(t, exps...) })
	})
}

// clusterRoutes returns the experiments that the backend of the cluster routes.
func (h *sharedHost) clusterRoutes() []string {
	h.t.Helper()
	if h.r.TrafficBackend == TrafficBackendNginx {
		return canaries(h.t, h.c)
	}
	return splitExperimentsOn(storedRoute(h.t, h.c, statusRoute))
}

// TestExternalShareFollowsTheExperiment follows the published share through the
// states of one experiment.
func TestExternalShareFollowsTheExperiment(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(externalExperiment(splitA, 10))
		clock := h.useClock()
		recorder := events.NewFakeRecorder(20)
		h.r.Recorder = recorder

		exp := h.wantReason("serving", splitA, reasonDelegated)
		h.wantShare("serving", splitA, "10", "")
		if got := h.clusterRoutes(); len(got) != 0 {
			t.Errorf("the backend of the cluster routes %v", got)
		}
		cond := trafficCondition(exp)
		if cond.Status != metav1.ConditionTrue || !strings.Contains(cond.Message, "10%") ||
			!strings.Contains(cond.Message, serviceNameFor(exp)) || !strings.Contains(cond.Message, "does not see") {
			t.Errorf("condition = %+v", cond)
		}
		if exp.Status.Traffic.Backend != TrafficBackendExternal || exp.Status.Traffic.Route != nil ||
			exp.Status.TrafficServing != servingTenPercent || exp.Status.Phase != experimentalv1.PhaseRunning {
			t.Errorf("status = %+v", exp.Status)
		}
		metric := `
# HELP expo_experiment_traffic_percent Traffic share served by a split Experiment, from 0 to 100.
# TYPE expo_experiment_traffic_percent gauge
expo_experiment_traffic_percent{experiment="` + splitA + `",namespace="` + h.key.Namespace + `"} 10
`
		if err := testutil.CollectAndCompare(&ExperimentCollector{Reader: h.c}, strings.NewReader(metric),
			"expo_experiment_traffic_percent"); err != nil {
			t.Error(err)
		}
		if got := <-recorder.Events; !strings.Contains(got, "Normal "+reasonDelegated) {
			t.Errorf("event = %q", got)
		}

		// Another writer changes the share, and the next pass sets it back.
		svc := h.service(splitA)
		svc.Annotations[annotationTrafficPercent] = "90"
		if err := h.c.Update(context.Background(), svc); err != nil {
			t.Fatal(err)
		}
		h.try(splitA)
		h.wantShare("after an edit", splitA, "10", "")

		h.setReady(0)
		exp = h.wantReason("without a ready pod", splitA, reasonWorkloadNotReady)
		h.wantShare("without a ready pod", splitA, "0", "2026-01-02T03:04:05Z")
		if exp.Status.TrafficServing != "0%" {
			t.Errorf("trafficServing = %q without a ready pod", exp.Status.TrafficServing)
		}
		clock.pass(time.Minute)
		h.try(splitA)
		h.wantShare("still without a ready pod", splitA, "0", "2026-01-02T03:04:05Z")
		h.setReady(1)
		h.try(splitA)
		h.wantShare("ready again", splitA, "10", "")

		h.change(splitA, setPercent(15))
		h.try(splitA)
		h.wantShare("raised", splitA, "15", "")

		h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TTL = new("soon") })
		exp = h.try(splitA)
		h.wantShare("with an invalid spec", splitA, "0", "2026-01-02T03:05:05Z")
		if exp.Status.Phase != experimentalv1.PhaseFailed || !h.exists(&appsv1.Deployment{}, splitA) {
			t.Errorf("phase = %s; want Failed, with its pods", exp.Status.Phase)
		}
		h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TTL = nil })
		h.try(splitA)
		h.wantShare("valid again", splitA, "15", "")

		// A share of 0 that the user asks for is withdrawn like any other.
		h.change(splitA, setPercent(0))
		h.wantReason("a share of 0", splitA, reasonDelegated)
		h.wantShare("a share of 0", splitA, "0", "2026-01-02T03:05:05Z")
	})
}

func TestExternalNeedsNoProductionIngress(t *testing.T) {
	exp := externalExperiment(splitA, 10)
	exp.Spec.Host = new("elsewhere.example.com")
	h := newSharedHost(t, exp)
	h.wantReason("a host without an Ingress", splitA, reasonDelegated)
	if got := h.service(splitA).Annotations[annotationHost]; got != "elsewhere.example.com" {
		t.Errorf("host = %q", got)
	}
}

func TestExternalNeedsAHost(t *testing.T) {
	exp := externalExperiment(splitA, 10)
	exp.Spec.Host = nil
	h := newSharedHost(t, exp)
	h.wantReason("without a host", splitA, reasonTrafficConfigError)
}

// TestExternalRefusesRoutingRules checks the controller's own refusal, for a
// cluster without the admission webhook.
func TestExternalRefusesRoutingRules(t *testing.T) {
	exp := externalExperiment(splitA, 10)
	exp.Spec.Match = &experimentalv1.TrafficMatch{Cookie: new("beta")}
	h := newSharedHost(t, exp)
	got := h.wantReason("with match", splitA, reasonTrafficConfigError)
	if !strings.Contains(got.Status.Message, "spec.match") {
		t.Errorf("message = %q", got.Status.Message)
	}
}

func TestExternalBudget(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(externalExperiment(splitA, 5), externalExperiment(splitB, 10), externalExperiment(splitC, 10))
		h.try(splitA)
		h.try(splitB)
		h.wantReason("over the budget", splitC, reasonHostBudgetExceeded)
		h.wantShare("within the budget", splitA, "5", "")
		h.wantShare("within the budget", splitB, "10", "")
		h.wantShare("over the budget", splitC, "0", "")

		h.change(splitA, setPercent(50))
		h.wantReason("raised over the budget", splitA, reasonHostBudgetExceeded)
		if got := h.service(splitA).Annotations[annotationTrafficPercent]; got != "0" {
			t.Errorf("share = %q over the budget", got)
		}
	})
}

// TestRouterConflict checks that the kind of router that a host has first
// stays, and that the other experiment starts once it is gone.
func TestRouterConflict(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(splitExperiment(splitA, statusHost, 5), externalExperiment(splitB, 10))
		h.wantReason("the first", splitA, trafficReady)
		before := h.clusterRoutes()
		got := h.wantReason("the external one", splitB, reasonRouterConflict)
		if got.Status.Phase != experimentalv1.PhaseFailed || !strings.Contains(got.Status.Message, splitA) {
			t.Errorf("phase %s, message %q; want Failed with the other's name", got.Status.Phase, got.Status.Message)
		}
		h.wantShare("in conflict", splitB, "0", "")
		h.wantReason("the first, again", splitA, trafficReady)
		if after := h.clusterRoutes(); !slices.Equal(before, after) || h.splitter() != nil {
			t.Errorf("routing changed from %v to %v", before, after)
		}
		h.change(splitA, disable)
		h.try(splitA)
		h.wantReason("the conflict ended", splitB, reasonDelegated)
		h.wantShare("the conflict ended", splitB, "10", "")

		// Now the external one is there first.
		h.change(splitA, enable)
		got = h.wantReason("the backend's", splitA, reasonRouterConflict)
		if !strings.Contains(got.Status.Message, splitB) {
			t.Errorf("message = %q", got.Status.Message)
		}
		if routes := h.clusterRoutes(); len(routes) != 0 {
			t.Errorf("the backend routes %v", routes)
		}
		// One without a share does not divide the host.
		h.setReady(1)
		h.change(splitA, setPercent(0))
		h.wantReason("without a share", splitA, trafficReady)
		h.wantReason("next to one without a share", splitB, reasonDelegated)
	})
}

// TestExternalWithoutAShareIsNotSplit checks that an external experiment with a
// share of 0 leaves the routing of the others as it is.
func TestExternalWithoutAShareIsNotSplit(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(externalExperiment(splitA, 0), splitExperiment(splitB, statusHost, 10))
		h.wantReason("a share of 0", splitA, reasonDelegated)
		h.wantReason("the backend's", splitB, trafficReady)
		if h.splitter() != nil || len(h.clusterRoutes()) != 1 {
			t.Errorf("routes = %v, splitter = %v; want only %s", h.clusterRoutes(), h.splitter() != nil, splitB)
		}
	})
}

// TestRouterChange moves a serving experiment to an external router and back.
func TestRouterChange(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(splitExperiment(splitA, statusHost, 10))
		pristine := storedRoute(t, h.c, statusRoute).Spec
		h.wantReason("the backend's", splitA, trafficReady)
		h.wantNoShare("the backend's")
		pods := &appsv1.Deployment{}
		h.exists(pods, splitA)

		h.change(splitA, setRouter(experimentalv1.RouterExternal))
		h.wantReason("moved out", splitA, reasonDelegated)
		h.wantShare("moved out", splitA, "10", "")
		if got := h.clusterRoutes(); len(got) != 0 {
			t.Errorf("the backend still routes %v", got)
		}
		if got := storedRoute(t, h.c, statusRoute).Spec; !equality.Semantic.DeepEqual(got, pristine) {
			t.Errorf("route = %+v, want it as it was", got)
		}

		h.change(splitA, setRouter(""))
		got := h.wantReason("moved back", splitA, trafficReady)
		h.wantNoShare("moved back")
		if len(h.clusterRoutes()) != 1 || got.Status.Traffic.Backend != h.r.TrafficBackend {
			t.Errorf("routes = %v, backend = %s", h.clusterRoutes(), got.Status.Traffic.Backend)
		}
		after := &appsv1.Deployment{}
		h.exists(after, splitA)
		if !equality.Semantic.DeepEqual(pods.Spec, after.Spec) || pods.UID != after.UID {
			t.Error("the pods were replaced")
		}
	})
}

// TestRouterChangeRemovesTheFormerRoutingFirst checks that no share is
// published while the backend still routes the experiment.
func TestRouterChangeRemovesTheFormerRoutingFirst(t *testing.T) {
	fail := false
	f := newSafetyFixture(t, TrafficBackendNginx, splitExperiment(splitA, statusHost, 10), failIngressDelete(&fail),
		readyWorkload(splitExperiment(splitA, statusHost, 10)), productionIngressFor(testNamespace, statusHost, "/"))
	h := &sharedHost{f}
	h.wantReason("the backend's", splitA, trafficReady)
	h.change(splitA, setRouter(experimentalv1.RouterExternal))
	fail = true
	if err := h.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the routing error", err)
	}
	h.wantNoShare("while the canary exists")
}

func TestLeavingSplitModeWithAnExternalRouter(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	h.useClock()
	h.try(splitA)
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.Traffic = experimentalv1.TrafficModeNone })
	exp := h.wantReason("none", splitA, "NoTrafficMode")
	h.wantShare("none", splitA, "0", "2026-01-02T03:04:05Z")
	if exp.Status.Traffic.Backend != TrafficBackendNginx {
		t.Errorf("backend = %s", exp.Status.Traffic.Backend)
	}
	h.change(splitA, setRouter(""))
	h.try(splitA)
	h.wantNoShare("none, without the router")
}

// TestDrainOnDisable checks that the pods stay for the drain time, also across
// a restart of the controller.
func TestDrainOnDisable(t *testing.T) {
	onBothBackends(t, func(t *testing.T, start func(...*experimentalv1.Experiment) *sharedHost) {
		h := start(externalExperiment(splitA, 10))
		clock := h.useClock()
		h.try(splitA)
		h.change(splitA, disable)
		if got := h.wait(); got != DefaultExternalRouterDrain {
			t.Errorf("wait = %s, want %s", got, DefaultExternalRouterDrain)
		}
		h.wantShare("disabled", splitA, "0", "2026-01-02T03:04:05Z")
		exp := h.stored()
		if exp.Status.Phase != experimentalv1.PhaseDisabled || exp.Status.TrafficServing != "0%" {
			t.Errorf("phase = %s, trafficServing = %s", exp.Status.Phase, exp.Status.TrafficServing)
		}

		clock.pass(20 * time.Second)
		h.r = &ExperimentReconciler{Client: h.r.Client, Scheme: h.r.Scheme, TrafficBackend: h.r.TrafficBackend, now: h.r.now}
		if got := h.wait(); got != 10*time.Second {
			t.Errorf("wait after a restart = %s, want 10s", got)
		}
		if !h.exists(&appsv1.Deployment{}, splitA) {
			t.Fatal("the pods are gone before the drain time")
		}
		clock.pass(10 * time.Second)
		if got := h.wait(); got != 0 {
			t.Errorf("wait = %s after the drain time", got)
		}
		if h.exists(&appsv1.Deployment{}, splitA) || h.service(splitA) != nil {
			t.Error("the experiment left its pods or its Service")
		}
	})
}

func TestEnableDuringTheDrain(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	h.useClock()
	h.try(splitA)
	before := &appsv1.Deployment{}
	h.exists(before, splitA)
	h.change(splitA, disable)
	h.wait()
	h.change(splitA, enable)
	h.wantReason("enabled again", splitA, reasonDelegated)
	h.wantShare("enabled again", splitA, "10", "")
	after := &appsv1.Deployment{}
	h.exists(after, splitA)
	if before.UID != after.UID || !equality.Semantic.DeepEqual(before.Spec, after.Spec) {
		t.Error("the pods were replaced")
	}
}

// TestNoDrainWithoutTraffic checks that an experiment that never published a
// share, or whose share fell long ago, is removed at once.
func TestNoDrainWithoutTraffic(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	h.setReady(0)
	h.try(splitA)
	h.wantShare("never ready", splitA, "0", "")
	h.change(splitA, disable)
	if got := h.wait(); got != 0 || h.exists(&appsv1.Deployment{}, splitA) {
		t.Errorf("wait = %s for an experiment that never served", got)
	}

	h = newSharedHost(t, externalExperiment(splitA, 10))
	clock := h.useClock()
	h.try(splitA)
	h.setReady(0)
	h.try(splitA)
	clock.pass(time.Hour)
	h.change(splitA, disable)
	if got := h.wait(); got != 0 || h.exists(&appsv1.Deployment{}, splitA) {
		t.Errorf("wait = %s for an experiment that was withdrawn long ago", got)
	}
}

func TestDrainOnDeletion(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	clock := h.useClock()
	h.r.ExternalRouterDrain = new(2 * time.Minute)
	h.try(splitA)
	if err := h.c.Delete(context.Background(), h.stored()); err != nil {
		t.Fatal(err)
	}
	if got := h.wait(); got != 2*time.Minute {
		t.Errorf("wait = %s, want the time of the flag", got)
	}
	h.wantShare("deleted", splitA, "0", "2026-01-02T03:04:05Z")
	clock.pass(119 * time.Second)
	if got := h.wait(); got != time.Second || !h.exists(&experimentalv1.Experiment{}, splitA) {
		t.Errorf("wait = %s; want the Experiment to stay for one more second", got)
	}
	clock.pass(time.Second)
	if got := h.wait(); got != 0 || h.exists(&experimentalv1.Experiment{}, splitA) {
		t.Errorf("wait = %s; want the Experiment gone", got)
	}
}

func TestDrainWhenNoLongerTargeted(t *testing.T) {
	t.Setenv("CLUSTER_NAME", thisCluster)
	h := newSharedHost(t, externalExperiment(splitA, 10))
	clock := h.useClock()
	h.try(splitA)
	h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.TargetClusters = []string{"elsewhere"} })
	if got := h.wait(); got != DefaultExternalRouterDrain || !h.exists(&appsv1.Deployment{}, splitA) {
		t.Errorf("wait = %s; want the drain time, with the pods", got)
	}
	h.wantShare("no longer targeted", splitA, "0", "2026-01-02T03:04:05Z")
	clock.pass(DefaultExternalRouterDrain)
	h.wait()
	if h.exists(&appsv1.Deployment{}, splitA) {
		t.Error("the pods are still there")
	}
}

func TestDrainOnWorkloadTypeChange(t *testing.T) {
	for _, to := range []experimentalv1.WorkloadType{
		experimentalv1.WorkloadTypeStatefulSet, experimentalv1.WorkloadTypeDeployment,
	} {
		exp := externalExperiment(splitA, 10)
		var old, replacement client.Object = &appsv1.Deployment{}, &appsv1.StatefulSet{}
		if to == experimentalv1.WorkloadTypeDeployment {
			exp.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet
			old, replacement = replacement, old
		}
		h := newSharedHost(t, exp)
		clock := h.useClock()
		h.wantReason("serving", splitA, reasonDelegated)
		h.change(splitA, func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = to })
		if got := h.wait(); got != DefaultExternalRouterDrain {
			t.Errorf("to %s: wait = %s, want %s", to, got, DefaultExternalRouterDrain)
		}
		h.wantShare("retyped", splitA, "0", "2026-01-02T03:04:05Z")
		if got := h.stored(); got.Status.Phase != experimentalv1.PhasePending || got.Status.TrafficServing != "0%" ||
			trafficCondition(got).Status != metav1.ConditionFalse {
			t.Errorf("to %s: status = %+v", to, got.Status)
		}
		if !h.exists(old, splitA) || h.exists(replacement, splitA) {
			t.Errorf("to %s: the workload was replaced before the drain time", to)
		}
		clock.pass(DefaultExternalRouterDrain)
		h.try(splitA)
		if h.exists(old, splitA) || !h.exists(replacement, splitA) {
			t.Errorf("to %s: the workload was not replaced after the drain time", to)
		}
	}
}

// TestWithdrawnAt checks the recorded time when it is not one that Expo wrote.
func TestWithdrawnAt(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 1, time.UTC)
	const roundedUp, before = "2026-01-02T03:04:06Z", "2026-01-01T00:00:00Z"
	r := &ExperimentReconciler{now: func() time.Time { return now }}
	for _, tc := range []struct{ name, share, recorded, want string }{
		{"falls now, rounded up", "10", "", roundedUp},
		{"fell before", "0", before, before},
		{"never served", "0", "", ""},
		{"not a time", "0", "yesterday", roundedUp},
		{"served after the record", "10", before, roundedUp},
	} {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
			annotationTrafficPercent: tc.share, annotationWithdrawnAt: tc.recorded}}}
		if got := r.withdrawnAt(svc); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestDrainIsNeverLongerThanTheFlag checks a time from a clock that is ahead.
func TestDrainIsNeverLongerThanTheFlag(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	clock := h.useClock()
	h.try(splitA)
	h.change(splitA, disable)
	h.wait()
	clock.pass(-time.Hour)
	if got := h.wait(); got != DefaultExternalRouterDrain {
		t.Errorf("wait = %s, want %s", got, DefaultExternalRouterDrain)
	}
}

// TestPodsStayWhenTheShareCannotBeWithdrawn fails the calls that withdraw a
// share, for each way to remove the pods.
func TestPodsStayWhenTheShareCannotBeWithdrawn(t *testing.T) {
	for name, change := range map[string]func(*experimentalv1.Experiment){
		"disable":       disable,
		"workload type": func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet },
		"traffic none":  func(e *experimentalv1.Experiment) { e.Spec.Traffic = experimentalv1.TrafficModeNone },
	} {
		fail := false
		exp := externalExperiment(splitA, 10)
		funcs := interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey,
			obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Service); ok && fail {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		}}
		h := &sharedHost{newSafetyFixture(t, TrafficBackendNginx, exp, funcs, readyWorkload(exp))}
		h.wantReason("serving", splitA, reasonDelegated)
		h.change(splitA, change)
		fail = true
		if err := h.pass(); !errors.Is(err, errAPI) {
			t.Errorf("%s: pass = %v, want %v", name, err, errAPI)
		}
		if !h.exists(&appsv1.Deployment{}, splitA) {
			t.Errorf("%s: the pods are gone", name)
		}
		if err := h.c.Delete(context.Background(), h.stored()); err != nil {
			t.Fatal(err)
		}
		if err := h.pass(); !errors.Is(err, errAPI) || !h.exists(&experimentalv1.Experiment{}, splitA) {
			t.Errorf("%s: pass after deletion = %v, want %v with the Experiment kept", name, err, errAPI)
		}
	}
}

// TestFailedReadsWhileLoweringTheShare fails the reads that follow the decision
// to send no traffic. The pass must report it and leave the pods.
func TestFailedReadsWhileLoweringTheShare(t *testing.T) {
	isShare := func(name string, obj client.Object) bool {
		_, ok := obj.(*corev1.Service)
		return ok && name == splitA+"-svc"
	}
	isIngress := func(_ string, obj client.Object) bool { _, ok := obj.(*networkingv1.Ingress); return ok }
	for _, tc := range []struct {
		name   string
		change func(*experimentalv1.Experiment)
		fails  func(name string, obj client.Object) bool
		// share is what the Service publishes after the failed pass.
		share string
	}{
		{"0 percent, published share", setPercent(0), isShare, "10"},
		{"disable, routing of the cluster", disable, isIngress, noShare},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fail := false
			exp := externalExperiment(splitA, 10)
			funcs := interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey,
				obj client.Object, opts ...client.GetOption) error {
				if fail && tc.fails(key.Name, obj) {
					return errAPI
				}
				return c.Get(ctx, key, obj, opts...)
			}}
			h := &sharedHost{newSafetyFixture(t, TrafficBackendNginx, exp, funcs, readyWorkload(exp))}
			clock := h.useClock()
			h.wantReason("serving", splitA, reasonDelegated)
			h.change(splitA, tc.change)
			fail = true
			if err := h.pass(); !errors.Is(err, errAPI) {
				t.Errorf("pass = %v, want %v", err, errAPI)
			}
			fail = false
			if got := h.service(splitA).Annotations[annotationTrafficPercent]; got != tc.share {
				t.Errorf("published share after the failure = %q, want %q", got, tc.share)
			}
			if !h.exists(&appsv1.Deployment{}, splitA) {
				t.Error("the pods are gone")
			}
			withdrawn := clock.Format(time.RFC3339)
			h.try(splitA)
			h.wantShare("after the reads succeed", splitA, noShare, withdrawn)
		})
	}
}

// TestForeignWorkloadOfTheOtherType checks that a workload that Expo does not
// own is not taken for the former one, so that the share stays.
func TestForeignWorkloadOfTheOtherType(t *testing.T) {
	exp := externalExperiment(splitA, 10)
	foreign := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: splitA, Namespace: exp.Namespace}}
	h := &sharedHost{newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, readyWorkload(exp), foreign)}
	for _, when := range []string{"first pass", "second pass"} {
		h.wantReason(when, splitA, reasonDelegated)
		h.wantShare(when, splitA, "10", "")
	}
	if !h.exists(&appsv1.StatefulSet{}, splitA) {
		t.Error("the foreign StatefulSet was deleted")
	}
}

// TestFailedShareWrites fails the calls that write a share. The pass must
// report it, so that it runs again, and must leave the pods.
func TestFailedShareWrites(t *testing.T) {
	fail := false
	exp := externalExperiment(splitA, 10)
	funcs := interceptor.Funcs{Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration,
		opts ...client.ApplyOption) error {
		if content, err := json.Marshal(obj); err != nil || fail && strings.Contains(string(content), `"kind":"Service"`) {
			return errors.Join(err, errAPI)
		}
		return c.Apply(ctx, obj, opts...)
	}}
	h := &sharedHost{newSafetyFixture(t, TrafficBackendNginx, exp, funcs, readyWorkload(exp))}
	h.wantReason("serving", splitA, reasonDelegated)
	for _, step := range []struct {
		name   string
		change func(*experimentalv1.Experiment)
	}{
		{"raise", setPercent(15)},
		{"withdraw", disable},
	} {
		h.change(splitA, step.change)
		fail = true
		if err := h.pass(); !errors.Is(err, errAPI) {
			t.Errorf("%s: pass = %v, want %v", step.name, err, errAPI)
		}
		if got := h.service(splitA).Annotations[annotationTrafficPercent]; got == noShare {
			t.Errorf("%s: published share = %q although the write failed", step.name, got)
		}
		if !h.exists(&appsv1.Deployment{}, splitA) {
			t.Errorf("%s: the pods are gone", step.name)
		}
		fail = false
		h.try(splitA)
	}
	h.wantShare("after the write succeeds", splitA, noShare, h.service(splitA).Annotations[annotationWithdrawnAt])

	fail = true
	if err := h.r.unpublishShare(context.Background(), h.stored()); !errors.Is(err, errAPI) {
		t.Errorf("unpublishShare = %v, want %v", err, errAPI)
	}
}

// TestExternalCleanupSplit checks that the router withdraws the share like the
// other routers remove their routing.
func TestExternalCleanupSplit(t *testing.T) {
	h := newSharedHost(t, externalExperiment(splitA, 10))
	h.useClock()
	h.wantReason("serving", splitA, reasonDelegated)
	exp := h.stored()
	if err := h.r.routerFor(exp).CleanupSplit(context.Background(), exp); err != nil {
		t.Fatal(err)
	}
	h.wantShare("after the cleanup", splitA, noShare, "2026-01-02T03:04:05Z")
}

// TestRouterMoveWakesTheHost checks that the others on a host learn that its
// router changed, although the share is the same.
func TestRouterMoveWakesTheHost(t *testing.T) {
	before := servingExperiment(splitExperiment(splitA, statusHost, 10), TrafficBackendNginx)
	after := servingExperiment(externalExperiment(splitA, 10), TrafficBackendExternal)
	if !hostClaimChanged.Update(event.UpdateEvent{ObjectOld: before, ObjectNew: after}) {
		t.Error("a new router does not reconcile the others on the host")
	}
	if hostClaimChanged.Update(event.UpdateEvent{ObjectOld: after, ObjectNew: after.DeepCopy()}) {
		t.Error("no change reconciles the others on the host")
	}
}

// servingExperiment returns exp as routed by backend.
func servingExperiment(exp *experimentalv1.Experiment, backend string) *experimentalv1.Experiment {
	setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionTrue, "Test", "")
	exp.Status.TrafficServing = servingTenPercent
	exp.Status.Traffic = &experimentalv1.TrafficStatus{Backend: backend}
	return exp
}

var _ = Describe("An experiment with an external router", func() {
	const name = "experiment-dyn-external-api"
	key := client.ObjectKey{Namespace: testNamespace, Name: name}

	It("accepts no other router", func() {
		exp := splitExperiment("experiment-dyn-external-enum", "enum.example.com", 10)
		exp.Namespace, exp.ResourceVersion = key.Namespace, ""
		exp.Spec.Router = "gateway"
		Expect(k8sClient.Create(ctx, exp)).To(MatchError(ContainSubstring(`supported values: "external"`)))
	})

	It("publishes its share through the API server", func() {
		exp := splitExperiment(name, "external.example.com", 10)
		exp.Namespace, exp.ResourceVersion = key.Namespace, ""
		exp.Spec.Router = experimentalv1.RouterExternal
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		DeferCleanup(func() {
			stored := &experimentalv1.Experiment{}
			Expect(k8sClient.Get(ctx, key, stored)).To(Succeed())
			Expect(k8sClient.Delete(ctx, stored)).To(Succeed())
		})

		published := func(g Gomega) map[string]string {
			svc := &corev1.Service{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: name + "-svc"}, svc)).To(Succeed())
			g.Expect(svc.Labels).To(HaveKeyWithValue(labelRouter, TrafficBackendExternal))
			g.Expect(svc.Annotations).To(HaveKeyWithValue(annotationHost, "external.example.com"))
			return svc.Annotations
		}
		setReady := func(ready int32) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				dep := &appsv1.Deployment{}
				g.Expect(k8sClient.Get(ctx, key, dep)).To(Succeed())
				dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation, Replicas: 1,
					UpdatedReplicas: 1, ReadyReplicas: ready, AvailableReplicas: ready}
				g.Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())
			}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		}
		wantShare := func(share string, more ...OmegaMatcher) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				got := published(g)
				g.Expect(got).To(HaveKeyWithValue(annotationTrafficPercent, share))
				for _, m := range more {
					g.Expect(got).To(m)
				}
			}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		}
		never := Not(HaveKey(annotationWithdrawnAt))

		wantShare("0", never)
		setReady(1)
		wantShare("10", never)

		By("setting back what another writer changes")
		svc := &corev1.Service{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: name + "-svc"}, svc)).To(Succeed())
		patch := client.MergeFrom(svc.DeepCopy())
		svc.Annotations[annotationTrafficPercent] = "90"
		Expect(k8sClient.Patch(ctx, svc, patch)).To(Succeed())
		wantShare("10")

		By("withdrawing and returning with the pods")
		setReady(0)
		wantShare("0", HaveKey(annotationWithdrawnAt))
		setReady(1)
		wantShare("10", never)

		By("keeping the pods after it is disabled")
		Expect(k8sClient.Get(ctx, key, exp)).To(Succeed())
		specPatch := client.MergeFrom(exp.DeepCopy())
		disable(exp)
		Expect(k8sClient.Patch(ctx, exp, specPatch)).To(Succeed())
		wantShare("0", HaveKey(annotationWithdrawnAt))
		Consistently(func() error {
			return k8sClient.Get(ctx, key, &appsv1.Deployment{})
		}, 2*time.Second, 200*time.Millisecond).Should(Succeed())
		Expect(k8sClient.Get(ctx, key, exp)).To(Succeed())
		Expect(exp.Status.Phase).To(Equal(experimentalv1.PhaseDisabled))

		By("moving to the backend of the cluster")
		specPatch = client.MergeFrom(exp.DeepCopy())
		enable(exp)
		exp.Spec.Router = ""
		Expect(k8sClient.Patch(ctx, exp, specPatch)).To(Succeed())
		Eventually(func(g Gomega) {
			svc := &corev1.Service{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: name + "-svc"}, svc)).To(Succeed())
			g.Expect(svc.Labels).NotTo(HaveKey(labelRouter))
			g.Expect(svc.Annotations).To(BeEmpty())
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
	})
})
