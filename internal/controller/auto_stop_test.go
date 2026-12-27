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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus/testutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
	"github.com/saleyn/expo/internal/webhook"
)

// deleteBranch sends the deletion of branch through the git webhook handler.
func deleteBranch(c client.Client, branch string) error {
	return webhook.NewExperimentHandler(c).HandlePush(&webhook.PushEvent{Ref: "refs/heads/" + branch, Deleted: true})
}

// checkRunning runs a pass and checks that the experiment runs or not, and that
// a stopped one has no workload.
func (f *safetyFixture) checkRunning(when string, want bool) *experimentalv1.Experiment {
	f.t.Helper()
	if err := f.pass(); err != nil && errorReason(err) != reasonWorkloadNotReady {
		f.t.Fatalf("%s: %v", when, err)
	}
	exp := f.stored()
	if running := exp.Status.Phase != experimentalv1.PhaseDisabled; running != want {
		f.t.Errorf("%s: phase %s, want running %v", when, exp.Status.Phase, want)
	}
	if got := f.exists(&appsv1.Deployment{}, exp.Name); got != want {
		f.t.Errorf("%s: Deployment exists %v, want %v", when, got, want)
	}
	return exp
}

// TestTTLStopLeavesTheSpec checks that an expired experiment stops, stays
// stopped when its spec is applied again, and is counted once.
func TestTTLStopLeavesTheSpec(t *testing.T) {
	exp := splitExperiment("experiment-dyn-expired", statusHost, 10)
	exp.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	exp.Spec.Enabled = new(true)
	exp.Spec.TTL = new("3h")
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	f.checkRunning("before the end", true)

	counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonTTL, "")
	before := testutil.ToFloat64(counter)
	f.update(func(e *experimentalv1.Experiment) { e.Spec.TTL = new("1h") })
	got := f.checkRunning("at the end", false)
	if !*got.Spec.Enabled {
		t.Error("the controller wrote spec.enabled, which a GitOps tool would revert")
	}
	if got.Status.Message != "Experiment auto-disabled after TTL: 1h" {
		t.Errorf("message = %q", got.Status.Message)
	}
	f.update(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(true) })
	f.checkRunning("after another apply", false)
	if n := testutil.ToFloat64(counter) - before; n != 1 {
		t.Errorf("counted %v TTL disables, want 1", n)
	}

	f.update(func(e *experimentalv1.Experiment) { e.Spec.TTL = new("4h") })
	if got := f.checkRunning("with a longer TTL", true); got.Status.Message != "" && got.Status.Phase == experimentalv1.PhaseRunning {
		t.Errorf("message = %q, want the old one cleared", got.Status.Message)
	}
}

// TestGitStopLastsUntilRestart checks what ends the stop of a deleted branch,
// and that applying the same spec does not.
func TestGitStopLastsUntilRestart(t *testing.T) {
	set := func(enabled bool) func(*experimentalv1.Experiment) {
		return func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(enabled) }
	}
	for _, tc := range []struct {
		name    string
		changes []func(*experimentalv1.Experiment)
		running bool
	}{
		{"applied again", []func(*experimentalv1.Experiment){set(true)}, false},
		{"restarted", []func(*experimentalv1.Experiment){
			func(e *experimentalv1.Experiment) { e.Restart(time.Now()) }}, true},
		{"disabled and enabled", []func(*experimentalv1.Experiment){set(false), set(true)}, true},
		{"moved to another branch and back", []func(*experimentalv1.Experiment){
			func(e *experimentalv1.Experiment) { e.Spec.Branch = "feature/next" },
			func(e *experimentalv1.Experiment) { e.Spec.Branch = testBranch }}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-gone", statusHost, 10)
			exp.Spec.Branch = testBranch
			f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
			f.checkRunning("before the deletion", true)
			if err := deleteBranch(f.c, testBranch); err != nil {
				t.Fatal(err)
			}
			if got := f.checkRunning("after the deletion", false); got.Spec.Enabled != nil {
				t.Errorf("spec.enabled = %v, want it left unset", *got.Spec.Enabled)
			}
			for _, change := range tc.changes {
				f.update(change)
				if err := f.pass(); err != nil && errorReason(err) != reasonWorkloadNotReady {
					t.Fatal(err)
				}
			}
			got := f.checkRunning(tc.name, tc.running)
			if kept := got.Status.AutoDisabled != nil; kept == tc.running {
				t.Errorf("record kept = %v, running = %v", kept, tc.running)
			}
		})
	}
}

// TestStopIsNotCountedFromAStaleRead checks that a pass on an old copy of an
// experiment that is already stopped fails instead of counting it again.
func TestStopIsNotCountedFromAStaleRead(t *testing.T) {
	exp := splitExperiment("experiment-dyn-stale", statusHost, 10)
	exp.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	exp.Spec.TTL = new("1h")
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	stale := f.stored()
	f.checkRunning("first pass", false)
	counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonTTL, "")
	before := testutil.ToFloat64(counter)
	if _, err := f.r.handleTTLExpiration(context.Background(), stale); !apierrors.IsConflict(err) {
		t.Errorf("handleTTLExpiration on a stale copy = %v, want a conflict", err)
	}
	if testutil.ToFloat64(counter) != before {
		t.Error("the stop was counted twice")
	}
}

// TestDisableDropsAnOldRecord checks that a record that a pass drops while it
// stores the Disabled phase does not come back from the API server's answer.
func TestDisableDropsAnOldRecord(t *testing.T) {
	exp := splitExperiment("experiment-dyn-old-record", statusHost, 10)
	exp.Spec.Enabled = new(false)
	exp.RecordAutoDisabled(experimentalv1.StopMerge, time.Now())
	exp.Status.Phase = experimentalv1.PhaseRunning
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	if got := f.checkRunning("disabled", false); got.Status.AutoDisabled != nil {
		t.Errorf("record = %+v, want none after the user disabled it", got.Status.AutoDisabled)
	}
}

// TestStopIsRetriedWhenItCannotBeRecorded checks that a stop whose phase cannot
// be stored returns the error and removes nothing yet.
func TestStopIsRetriedWhenItCannotBeRecorded(t *testing.T) {
	for name, mutate := range map[string]func(*experimentalv1.Experiment){
		"TTL":     func(e *experimentalv1.Experiment) { e.Spec.TTL = new("1h") },
		"by user": func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) },
	} {
		exp := splitExperiment("experiment-dyn-unrecorded", statusHost, 10)
		exp.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))
		fail := true
		f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object,
				patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if fail {
					return errAPI
				}
				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}, readyWorkload(exp))
		f.checkRunning(name+": before the stop", true)
		f.update(mutate)
		if err := f.pass(); !errors.Is(err, errAPI) {
			t.Errorf("%s: pass = %v, want %v", name, err, errAPI)
		}
		if !f.exists(&appsv1.Deployment{}, exp.Name) {
			t.Errorf("%s: the workload was removed before the stop was recorded", name)
		}
		fail = false
		f.checkRunning(name+": after a retry", false)
	}
}

func TestStoppedExperimentFreesItsHost(t *testing.T) {
	older := splitExperiment("experiment-dyn-older", statusHost, 20)
	older.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
	older.RecordAutoDisabled(experimentalv1.StopMerge, time.Now())
	exp := splitExperiment("experiment-dyn-newer", statusHost, 10)
	exp.CreationTimestamp = metav1.Now()
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, older)
	if conflict, name, err := f.r.checkCanaryConflict(context.Background(), exp); conflict || err != nil {
		t.Errorf("conflict with %q, error %v; want the host free", name, err)
	}
}

func TestStopPredicates(t *testing.T) {
	exp := func(mutate func(*experimentalv1.Experiment)) client.Object {
		e := splitExperiment("experiment-dyn-watch", statusHost, 10)
		mutate(e)
		return e
	}
	same := func(*experimentalv1.Experiment) {}
	for _, tc := range []struct {
		name         string
		after        client.Object
		self, others bool
	}{
		{"no change", exp(same), false, false},
		{"record", exp(func(e *experimentalv1.Experiment) {
			e.RecordAutoDisabled(experimentalv1.StopMerge, time.Now())
		}), true, false},
		{"restart", exp(func(e *experimentalv1.Experiment) {
			e.Annotations = map[string]string{experimentalv1.AnnotationRestartedAt: "2026-05-01T12:00:00Z"}
		}), true, false},
		{"another annotation", exp(func(e *experimentalv1.Experiment) {
			e.Annotations = map[string]string{"example.com/note": "x"}
		}), false, false},
		{"stopped", exp(func(e *experimentalv1.Experiment) {
			e.Status.Phase = experimentalv1.PhaseDisabled
		}), false, true},
		{"another kind", &corev1.Pod{}, false, false},
	} {
		update := event.UpdateEvent{ObjectOld: exp(same), ObjectNew: tc.after}
		if got := stopChanged.Update(update); got != tc.self {
			t.Errorf("%s: stopChanged = %v, want %v", tc.name, got, tc.self)
		}
		if got := hostClaimChanged.Update(update); got != tc.others {
			t.Errorf("%s: hostClaimChanged = %v, want %v", tc.name, got, tc.others)
		}
	}
}

// The running manager must react to a stop and to a restart. Neither changes
// the spec, so only the watch predicates bring them to the reconciler.
var _ = Describe("Stop by a git event", func() {
	It("removes the workload and brings it back on a restart", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "test-git-stop", Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch: "feature/git-stop", WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic: experimentalv1.TrafficModeNone, Enabled: new(true),
			},
		}
		key := client.ObjectKeyFromObject(exp)
		workload := func() error { return k8sClient.Get(ctx, key, &appsv1.Deployment{}) }
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		Eventually(workload, 15*time.Second, 100*time.Millisecond).Should(Succeed())

		Expect(deleteBranch(k8sClient, exp.Spec.Branch)).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(workload()) }, 15*time.Second, 100*time.Millisecond).
			Should(BeTrue())
		Expect(k8sClient.Get(ctx, key, exp)).To(Succeed())
		Expect(*exp.Spec.Enabled).To(BeTrue(), "the spec stays as it was applied")
		Expect(exp.Status.AutoDisabled).NotTo(BeNil())

		Eventually(func() error {
			if err := k8sClient.Get(ctx, key, exp); err != nil {
				return err
			}
			exp.Restart(time.Now())
			return k8sClient.Update(ctx, exp)
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		Eventually(workload, 15*time.Second, 100*time.Millisecond).Should(Succeed())
		Eventually(func() (*experimentalv1.AutoDisabled, error) {
			err := k8sClient.Get(ctx, key, exp)
			return exp.Status.AutoDisabled, err
		}, 10*time.Second, 100*time.Millisecond).Should(BeNil())
		Expect(k8sClient.Delete(ctx, exp)).To(Succeed())
	})
})
