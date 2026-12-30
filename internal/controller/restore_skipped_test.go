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
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	skippedOne = "experiment-dyn-skip-one"
	skippedTwo = "experiment-dyn-skip-two"
)

func restoreSkipped(exp *experimentalv1.Experiment) string {
	if c := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionRestoreSkipped); c != nil {
		return string(c.Status) + " " + c.Reason + ": " + c.Message
	}
	return ""
}

// rewriteBackends replaces the backends of the first rule, as a writer does that
// knows nothing of the experiments on the route.
func rewriteBackends(weight int32) func(*gatewayv1.HTTPRoute) {
	return func(r *gatewayv1.HTTPRoute) {
		r.Spec.Rules[0].BackendRefs = []gatewayv1.HTTPBackendRef{prodRef("rewritten", new(weight))}
	}
}

// addBackend adds a production backend next to those that the split scaled.
func addBackend(r *gatewayv1.HTTPRoute) {
	r.Spec.Rules[0].BackendRefs = append(r.Spec.Rules[0].BackendRefs, prodRef("extra", new(int32(7))))
}

// TestStripSplitReportsWhatItSkips has every edit of a weighted route that a
// restore has to deal with, and checks both the weights and the report.
func TestStripSplitReportsWhatItSkips(t *testing.T) {
	const unknown, kept = "rule 0 did not get its original weights back", "rule 0 keeps the backends and weights"
	for _, tc := range []struct {
		name   string
		shared bool // A second experiment stays on the route.
		edit   func(*gatewayv1.HTTPRoute)
		want   []string // One part of each message.
		first  []int32  // The weights of the first rule.
	}{
		{"unchanged", false, func(*gatewayv1.HTTPRoute) {}, nil, []int32{2, 3}},
		{"unchanged and shared", true, func(*gatewayv1.HTTPRoute) {}, nil, []int32{190, 285, 25}},
		{"weights alone edited", false, func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules[0].BackendRefs[0].Weight = new(int32(50))
		}, nil, []int32{2, 3}},
		{"rule removed", false, func(r *gatewayv1.HTTPRoute) { r.Spec.Rules = r.Spec.Rules[1:] }, nil, []int32{-1}},
		{"spec reverted", false, func(r *gatewayv1.HTTPRoute) {
			r.Spec.Rules = []gatewayv1.HTTPRouteRule{weightedRule("/x", 2, 3), weightedRule("/", -1)}
		}, nil, []int32{2, 3}},
		{"rule rewritten", false, rewriteBackends(5), []string{kept}, []int32{5}},
		{"rule rewritten and shared", true, rewriteBackends(5), []string{kept}, []int32{475, 25}},
		{"rule rewritten behind a new one", false, func(r *gatewayv1.HTTPRoute) {
			rewriteBackends(5)(r)
			r.Spec.Rules = append([]gatewayv1.HTTPRouteRule{weightedRule("/new", 7)}, r.Spec.Rules...)
		}, []string{"rule 1 keeps the backends and weights"}, []int32{7}},
		{"backend added", false, addBackend, []string{unknown}, []int32{180, 270, 7}},
		{"record lost", false, func(r *gatewayv1.HTTPRoute) { r.Annotations = nil },
			[]string{unknown, "rule 1 did not get its original weights back"}, []int32{180, 270}},
		{"no room for the other split", true, rewriteBackends(20000),
			[]string{kept, "can no longer take the splits of " + skippedTwo}, []int32{20000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			one := splitExperiment(skippedOne, statusHost, 10)
			route := routeOf(weightedRule("/x", 2, 3), weightedRule("/", -1))
			mustApply(t, route, one)
			if tc.shared {
				mustApply(t, route, splitExperiment(skippedTwo, statusHost, 5))
			}
			tc.edit(route)
			got := stripSplit(route, one)
			if len(got) != len(tc.want) {
				t.Fatalf("report = %q, want %d messages", got, len(tc.want))
			}
			for i, want := range tc.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("message %q does not contain %q", got[i], want)
				}
			}
			if first := weightsOf(route)[0]; !slices.Equal(first, tc.first) {
				t.Errorf("weights of the first rule = %v, want %v", first, tc.first)
			}
			if weightedBy(route, one) {
				t.Error("the route still carries the experiment")
			}
		})
	}
}

// skipFixture runs two experiments on one route, both routed, and records the
// Events. Both keep their UID, without which no Event is sent.
func skipFixture(t *testing.T, funcs interceptor.Funcs) (f *safetyFixture, recorder *events.FakeRecorder) {
	t.Helper()
	one, two := splitExperiment(skippedOne, statusHost, 10), splitExperiment(skippedTwo, statusHost, 5)
	one.UID, two.UID = "one", "two"
	f = newSafetyFixture(t, TrafficBackendGateway, one, funcs, two, readyWorkload(one), readyWorkload(two))
	for _, name := range []string{skippedOne, skippedTwo} {
		if err := passOf(f, name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := f.weights(); !slices.Equal(got, []int32{85, 10, 5}) {
		t.Fatalf("weights = %v before the edit", got)
	}
	recorder = events.NewFakeRecorder(10)
	f.r.Recorder = recorder
	return f, recorder
}

func passOf(f *safetyFixture, name string) error {
	_, err := f.r.Reconcile(context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKey{Name: name, Namespace: testNamespace}})
	return err
}

func editRoute(t *testing.T, f *safetyFixture, edit func(*gatewayv1.HTTPRoute)) {
	t.Helper()
	route := storedRoute(t, f.c, statusRoute)
	edit(route)
	if err := f.c.Update(context.Background(), route); err != nil {
		t.Fatal(err)
	}
}

// skipEvents returns the RestoreSkipped Events so far.
func skipEvents(recorder *events.FakeRecorder) (found []string) {
	for {
		select {
		case e := <-recorder.Events:
			if strings.Contains(e, " "+experimentalv1.ConditionRestoreSkipped+" ") {
				found = append(found, e)
			}
		default:
			return found
		}
	}
}

func setEnabled(f *safetyFixture, enabled bool) {
	f.update(func(exp *experimentalv1.Experiment) {
		exp.Generation++
		exp.Spec.Enabled = new(enabled)
	})
}

// TestCleanupReportsSkippedRestore rewrites the route between an active split
// and its cleanup, so that the split of the other experiment does not fit any
// more. The stopped experiment must say so, once, until it starts again.
func TestCleanupReportsSkippedRestore(t *testing.T) {
	f, recorder := skipFixture(t, interceptor.Funcs{})
	editRoute(t, f, rewriteBackends(20000))
	setEnabled(f, false)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	got := f.stored()
	message := restoreSkipped(got)
	for _, want := range []string{"True " + reasonRouteChanged, "HTTPRoute " + statusRoute + " rule 0 keeps",
		"can no longer take the splits of " + skippedTwo, "backend weights sum to 20000"} {
		if !strings.Contains(message, want) {
			t.Errorf("condition %q does not contain %q", message, want)
		}
	}
	if got.Status.Phase != experimentalv1.PhaseDisabled {
		t.Errorf("phase = %s, want Disabled", got.Status.Phase)
	}
	if w := f.weights(); !slices.Equal(w, []int32{20000}) {
		t.Errorf("weights = %v, want those of the other writer", w)
	}
	if e := skipEvents(recorder); len(e) != 1 || !strings.HasPrefix(e[0], "Warning ") {
		t.Errorf("events = %q, want one warning", e)
	}

	if err := passOf(f, skippedTwo); errorReason(err) != reasonTrafficConfigError {
		t.Errorf("the other experiment's pass = %v, want %s", err, reasonTrafficConfigError)
	}

	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if again := restoreSkipped(f.stored()); again != message {
		t.Errorf("after another pass the condition is %q", again)
	}
	if e := skipEvents(recorder); len(e) != 0 {
		t.Errorf("another pass sent %q", e)
	}

	editRoute(t, f, rewriteBackends(1))
	setEnabled(f, true)
	if err := f.pass(); errorReason(err) != reasonWorkloadNotReady { // Its pod was deleted.
		t.Fatal(err)
	}
	if left := restoreSkipped(f.stored()); left != "" {
		t.Errorf("the experiment runs again with %q", left)
	}
}

// TestCleanRestoreReportsNothing checks that no condition or Event appears when
// the route gets back what it had.
func TestCleanRestoreReportsNothing(t *testing.T) {
	f, recorder := skipFixture(t, interceptor.Funcs{})
	setEnabled(f, false)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if got, e := restoreSkipped(f.stored()), skipEvents(recorder); got != "" || len(e) != 0 {
		t.Errorf("condition %q, events %q", got, e)
	}
	if w := f.weights(); !slices.Equal(w, []int32{95, 5}) {
		t.Errorf("weights = %v, want the other split alone", w)
	}
}

// TestRunningExperimentTakesOverAnEdit checks the pass that an edit starts. A
// rewritten rule becomes the new original, so nothing is skipped then or later.
// An added backend makes the original weights unknown, which only this pass can
// report.
func TestRunningExperimentTakesOverAnEdit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*gatewayv1.HTTPRoute)
		want  string
		after []int32 // The weights once both experiments are gone.
	}{
		{"rule rewritten", rewriteBackends(4), "", []int32{4}},
		{"backend added", addBackend, "rule 0 did not get its original weights back", []int32{85, 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, recorder := skipFixture(t, interceptor.Funcs{})
			editRoute(t, f, tc.edit)
			if err := f.pass(); err != nil {
				t.Fatal(err)
			}
			got, sent := restoreSkipped(f.stored()), skipEvents(recorder)
			if tc.want == "" && (got != "" || len(sent) != 0) {
				t.Errorf("condition %q, events %q, want none", got, sent)
			}
			if tc.want != "" && (!strings.Contains(got, tc.want) || len(sent) != 1) {
				t.Errorf("condition %q, events %q, want %q once", got, sent, tc.want)
			}
			for _, name := range []string{skippedOne, skippedTwo} {
				exp := &experimentalv1.Experiment{}
				key := client.ObjectKey{Name: name, Namespace: testNamespace}
				if err := f.c.Get(context.Background(), key, exp); err != nil {
					t.Fatal(err)
				}
				exp.Spec.Enabled = new(false)
				if err := f.c.Update(context.Background(), exp); err != nil {
					t.Fatal(err)
				}
				if err := passOf(f, name); err != nil {
					t.Fatal(err)
				}
			}
			if w := f.weights(); !slices.Equal(w, tc.after) {
				t.Errorf("weights = %v, want %v", w, tc.after)
			}
			if e := skipEvents(recorder); len(e) != 0 {
				t.Errorf("the cleanup sent %q", e)
			}
		})
	}
}

// TestSkippedRestoreSurvivesStatusConflict loses the status write of the pass
// that restores the route. No later pass can find out what it skipped.
func TestSkippedRestoreSurvivesStatusConflict(t *testing.T) {
	conflicts := 0
	f, recorder := skipFixture(t, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object,
			opts ...client.SubResourceUpdateOption) error {
			if _, ok := obj.(*experimentalv1.Experiment); ok && conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{}, obj.GetName(), errAPI)
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
	editRoute(t, f, rewriteBackends(20000))
	setEnabled(f, false)
	conflicts = 2
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if got := restoreSkipped(f.stored()); conflicts != 0 || !strings.Contains(got, skippedTwo) {
		t.Errorf("condition %q with %d conflicts left", got, conflicts)
	}
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if got := restoreSkipped(f.stored()); !strings.Contains(got, skippedTwo) {
		t.Errorf("the next pass left %q", got)
	}
	if e := skipEvents(recorder); len(e) != 1 {
		t.Errorf("events = %q, want one", e)
	}
}

// TestStatusConflictThenFailedReadIsAnError checks that a pass does not end
// quietly when it can store the condition neither with its status nor on the
// latest version of the experiment.
func TestStatusConflictThenFailedReadIsAnError(t *testing.T) {
	armed, conflicted := false, false
	f, _ := skipFixture(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
			opts ...client.GetOption) error {
			if _, ok := obj.(*experimentalv1.Experiment); ok && conflicted {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object,
			opts ...client.SubResourceUpdateOption) error {
			if _, ok := obj.(*experimentalv1.Experiment); ok && armed {
				conflicted = true
				return apierrors.NewConflict(schema.GroupResource{}, obj.GetName(), errAPI)
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
	editRoute(t, f, rewriteBackends(20000))
	setEnabled(f, false)
	armed = true
	if err := f.pass(); !conflicted || !errors.Is(err, errAPI) {
		t.Errorf("conflict = %v, err = %v, want the read error", conflicted, err)
	}
}

// TestDeletedExperimentReportsSkippedRestore checks the two ways to delete an
// experiment. With the finalizer there is an object for the Event. Without it
// the object is gone, and the restore must work all the same.
func TestDeletedExperimentReportsSkippedRestore(t *testing.T) {
	for _, finalizer := range []bool{true, false} {
		f, recorder := skipFixture(t, interceptor.Funcs{})
		editRoute(t, f, rewriteBackends(20000))
		if !finalizer {
			f.update(func(exp *experimentalv1.Experiment) { exp.Finalizers = nil })
		}
		exp := &experimentalv1.Experiment{ObjectMeta: metav1.ObjectMeta{Name: skippedOne, Namespace: testNamespace}}
		if err := f.c.Delete(context.Background(), exp); err != nil {
			t.Fatal(err)
		}
		if err := f.pass(); err != nil {
			t.Fatal(err)
		}
		if weightedBy(storedRoute(t, f.c, statusRoute), exp) {
			t.Error("the route still carries the experiment")
		}
		if e := skipEvents(recorder); (len(e) == 1) != finalizer {
			t.Errorf("finalizer %v: events = %q", finalizer, e)
		}
	}
}

// TestLostRecordAtFullShare deletes the record of an experiment that has all of
// the traffic, when every production weight on the route is 0. Production must
// not stay at 0, which would fail every request, whatever its weights were.
func TestLostRecordAtFullShare(t *testing.T) {
	exp := splitExperiment(skippedOne, statusHost, 100)
	route := routeOf(weightedRule("/x", 2, 3), weightedRule("/", -1))
	mustApply(t, route, exp)
	if got := weightsOf(route)[0]; !slices.Equal(got, []int32{0, 0, 500}) {
		t.Fatalf("weights = %v at 100 percent", got)
	}
	route.Annotations = nil
	skipped := stripSplit(route, exp)
	if got := weightsOf(route); !slices.EqualFunc(got, [][]int32{{-1, -1}, {-1}}, slices.Equal) {
		t.Errorf("weights = %v, want an equal share for each backend", got)
	}
	if len(skipped) != 2 {
		t.Errorf("report = %q, want one message per rule", skipped)
	}
}
