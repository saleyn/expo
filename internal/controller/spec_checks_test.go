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
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// specErrorReason runs one pass of exp and returns its SpecValid reason,
// checking that the pass reports the experiment Failed.
func specErrorReason(t *testing.T, exp *experimentalv1.Experiment) string {
	t.Helper()
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	stored := f.stored()
	cond := meta.FindStatusCondition(stored.Status.Conditions, experimentalv1.ConditionSpecValid)
	if stored.Status.Phase != experimentalv1.PhaseFailed || cond == nil || cond.Status != metav1.ConditionFalse {
		t.Fatalf("status = %+v, want Failed with SpecValid False", stored.Status)
	}
	if got := f.weights(); !slices.Equal(got, []int32{1}) {
		t.Errorf("weights = %v, want no split for an invalid experiment", got)
	}
	return cond.Reason
}

func TestInvalidTTLIsASpecError(t *testing.T) {
	for _, ttl := range []string{"7days", "-1h"} {
		exp := splitExperiment("experiment-dyn-ttl", statusHost, 10)
		exp.Spec.TTL = new(ttl)
		if reason := specErrorReason(t, exp); reason != "TTLError" {
			t.Errorf("TTL %q: SpecValid reason = %s, want TTLError", ttl, reason)
		}
	}
}

func TestLongNameIsASpecError(t *testing.T) {
	exp := splitExperiment("experiment-dyn-"+strings.Repeat("n", experimentalv1.MaxNameLength), statusHost, 10)
	if reason := specErrorReason(t, exp); reason != "NameError" {
		t.Errorf("SpecValid reason = %s, want NameError", reason)
	}
}

func TestAllModeExperimentsAreRechecked(t *testing.T) {
	ctx := context.Background()
	r := &ExperimentReconciler{TrafficBackend: TrafficBackendGateway}
	exp := splitExperiment("experiment-dyn-recheck", statusHost, 10)
	exp.CreationTimestamp = metav1.Now()
	if res, _ := r.nextCheck(ctx, exp); res.RequeueAfter != 0 {
		t.Errorf("split experiment without TTL requeues after %v", res.RequeueAfter)
	}

	exp.Spec.Traffic = experimentalv1.TrafficModeAll
	if res, _ := r.nextCheck(ctx, exp); res.RequeueAfter != baselineRecheckInterval {
		t.Errorf("all-mode requeue = %v, want %v", res.RequeueAfter, baselineRecheckInterval)
	}
	exp.Spec.TTL = new("7d")
	if res, _ := r.nextCheck(ctx, exp); res.RequeueAfter != baselineRecheckInterval {
		t.Errorf("all-mode requeue with a distant TTL = %v, want %v", res.RequeueAfter, baselineRecheckInterval)
	}
	exp.Spec.TTL = new("10s")
	if res, _ := r.nextCheck(ctx, exp); res.RequeueAfter <= 0 || res.RequeueAfter > 11*time.Second {
		t.Errorf("all-mode requeue with a near TTL = %v, want the TTL", res.RequeueAfter)
	}
}

func TestPickBaselinePodPrefersAServingPod(t *testing.T) {
	pod := func(name string, phase corev1.PodPhase, ready, deleting bool) corev1.Pod {
		p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.PodStatus{Phase: phase}}
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: status}}
		if deleting {
			now := metav1.Now()
			p.DeletionTimestamp = &now
		}
		return p
	}
	for _, tc := range []struct {
		pods []corev1.Pod
		want string
	}{
		{nil, ""},
		{[]corev1.Pod{
			pod("terminating", corev1.PodRunning, true, true),
			pod("pending", corev1.PodPending, false, false),
			pod("serving", corev1.PodRunning, true, false),
		}, "serving"},
		{[]corev1.Pod{
			pod("terminating", corev1.PodRunning, true, true),
			pod("starting", corev1.PodRunning, false, false),
		}, "starting"},
		{[]corev1.Pod{pod("terminating", corev1.PodRunning, true, true)}, "terminating"},
	} {
		got := pickBaselinePod(tc.pods)
		name := ""
		if len(got) > 0 {
			name = got[0].Name
		}
		if name != tc.want || len(got) > 1 {
			t.Errorf("pickBaselinePod = %v, want %q", got, tc.want)
		}
	}
}

func TestPodWithoutReadyConditionIsNotReady(t *testing.T) {
	if podReady(&corev1.Pod{}) {
		t.Error("a pod that reports no Ready condition counts as ready")
	}
}
