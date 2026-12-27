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

package webhook

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func newExperiment(name, branch string, disableOnMerge *bool) *experimentalv1.Experiment {
	enabled := true
	return &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: experimentalv1.ExperimentSpec{
			Branch:         branch,
			Enabled:        &enabled,
			DisableOnMerge: disableOnMerge,
		},
	}
}

func newFakeClient(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	b := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&experimentalv1.Experiment{}).
		WithObjects(objs...)
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	return b.Build()
}

func getExperiment(t *testing.T, c client.Client, name string) *experimentalv1.Experiment {
	t.Helper()
	exp := &experimentalv1.Experiment{}
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: name}, exp); err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return exp
}

// mergeEvent is a merge of checkoutBranch.
var mergeEvent = experimentalv1.AutoDisabled{Reason: experimentalv1.StopMerge, Branch: checkoutBranch}

// isDisabled reports whether something stops exp. A git event leaves
// spec.enabled alone, so a tool that applies the spec cannot undo the stop.
func isDisabled(exp *experimentalv1.Experiment) bool {
	return exp.StopCause(time.Now()) != ""
}

func TestHandlePushDeletedBranchDisablesMatchingExperiments(t *testing.T) {
	c := newFakeClient(t, nil,
		newExperiment(testExpA, checkoutBranch, nil),
		newExperiment("experiment-dyn-b", checkoutBranch, nil),
		newExperiment("experiment-dyn-other", mainBranch, nil),
	)
	h := NewExperimentHandler(c)

	err := h.HandlePush(&PushEvent{
		Ref:     "refs/heads/" + checkoutBranch,
		Deleted: true,
	})
	if err != nil {
		t.Fatalf("HandlePush: %v", err)
	}

	for _, name := range []string{testExpA, "experiment-dyn-b"} {
		exp := getExperiment(t, c, name)
		if !isDisabled(exp) {
			t.Errorf("%s should be disabled", name)
		}
		if exp.Status.Phase != experimentalv1.PhaseDisabled {
			t.Errorf("%s phase = %q, want Disabled", name, exp.Status.Phase)
		}
		if exp.Status.Message == "" {
			t.Errorf("%s has no status message", name)
		}
	}
	if isDisabled(getExperiment(t, c, "experiment-dyn-other")) {
		t.Error("experiment on another branch should stay enabled")
	}
}

func TestHandlePushNotDeletedIsNoOp(t *testing.T) {
	c := newFakeClient(t, nil, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	if err := h.HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch}); err != nil {
		t.Fatalf("HandlePush: %v", err)
	}
	if isDisabled(getExperiment(t, c, testExpA)) {
		t.Error("push without deletion must not disable experiments")
	}
}

func TestHandlePullRequestClosedDisablesOnMergeExperiments(t *testing.T) {
	onMerge := true
	keep := false
	c := newFakeClient(t, nil,
		newExperiment("experiment-dyn-merge", checkoutBranch, &onMerge),
		newExperiment("experiment-dyn-keep", checkoutBranch, &keep),
		newExperiment("experiment-dyn-unset", checkoutBranch, nil),
		newExperiment("experiment-dyn-elsewhere", mainBranch, &onMerge),
	)
	h := NewExperimentHandler(c)

	err := h.HandlePullRequest(&PullRequestEvent{
		Action:      actionClosed,
		PullRequest: PullRequest{Head: Branch{Ref: checkoutBranch}, Merged: true},
	})
	if err != nil {
		t.Fatalf("HandlePullRequest: %v", err)
	}

	if !isDisabled(getExperiment(t, c, "experiment-dyn-merge")) {
		t.Error("experiment with disableOnMerge=true should be disabled")
	}
	for _, name := range []string{"experiment-dyn-keep", "experiment-dyn-unset", "experiment-dyn-elsewhere"} {
		if isDisabled(getExperiment(t, c, name)) {
			t.Errorf("%s should stay enabled", name)
		}
	}
}

func TestHandlePullRequestNotClosedIsNoOp(t *testing.T) {
	onMerge := true
	c := newFakeClient(t, nil, newExperiment("experiment-dyn-merge", checkoutBranch, &onMerge))
	h := NewExperimentHandler(c)

	err := h.HandlePullRequest(&PullRequestEvent{
		Action:      "opened",
		PullRequest: PullRequest{Head: Branch{Ref: checkoutBranch}},
	})
	if err != nil {
		t.Fatalf("HandlePullRequest: %v", err)
	}
	if isDisabled(getExperiment(t, c, "experiment-dyn-merge")) {
		t.Error("opened PR must not disable experiments")
	}
}

func TestListFailureIsReturned(t *testing.T) {
	funcs := &interceptor.Funcs{
		List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
			return errors.New("list unavailable")
		},
	}
	h := NewExperimentHandler(newFakeClient(t, funcs))

	if err := h.HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch, Deleted: true}); err == nil {
		t.Error("HandlePush should return the list error")
	}
	if err := h.HandlePullRequest(&PullRequestEvent{Action: actionClosed, PullRequest: PullRequest{Head: Branch{Ref: checkoutBranch}, Merged: true}}); err == nil {
		t.Error("HandlePullRequest should return the list error")
	}
}

func TestDisableRetriesOnConflict(t *testing.T) {
	conflicts := 1
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Group: "expo.aleynikov.org", Resource: "experiments"}, obj.GetName(), errors.New("stale"))
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	if _, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg"); err != nil {
		t.Fatalf("disableExperiment should retry after conflict: %v", err)
	}
	exp := getExperiment(t, c, testExpA)
	if !isDisabled(exp) || exp.Status.Message != "msg" {
		t.Errorf("experiment not disabled with message after retry: enabled=%v message=%q", exp.Spec.Enabled, exp.Status.Message)
	}
}

func TestDisableReturnsNonConflictError(t *testing.T) {
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
			return errors.New("forbidden")
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	_, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if err == nil {
		t.Fatal("disableExperiment should return a non-conflict error")
	}
}

// TestFailedDisableFailsTheDelivery checks that an experiment that cannot be
// disabled fails the delivery, and does not keep the others from being
// disabled.
func TestFailedDisableFailsTheDelivery(t *testing.T) {
	const other = "experiment-dyn-z"
	errForbidden := errors.New("forbidden")
	for name, handle := range map[string]func(*ExperimentHandler) error{
		"branch deleted": func(h *ExperimentHandler) error {
			return h.HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch, Deleted: true})
		},
		"branch merged": func(h *ExperimentHandler) error {
			return h.disableExperimentsOnMerge(context.Background(), checkoutBranch, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			// failure is what the update of the first experiment returns.
			failure := errForbidden
			funcs := &interceptor.Funcs{
				SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if obj.GetName() == testExpA {
						return failure
					}
					return c.SubResource(sub).Update(ctx, obj, opts...)
				},
			}
			c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, new(true)),
				newExperiment(other, checkoutBranch, new(true)))
			h := NewExperimentHandler(c)

			if err := handle(h); !errors.Is(err, errForbidden) {
				t.Errorf("error = %v, want the failed update", err)
			}
			if !isDisabled(getExperiment(t, c, other)) {
				t.Error("the other experiment was not disabled")
			}

			// An experiment deleted since the list needs no disable.
			failure = apierrors.NewNotFound(schema.GroupResource{}, testExpA)
			if err := handle(h); err != nil {
				t.Errorf("error = %v, want none for a deleted experiment", err)
			}
		})
	}
}

// TestDisableRetriesTransientErrors checks that an API server that is briefly
// unavailable does not leave the experiment of a deleted branch running.
func TestDisableRetriesTransientErrors(t *testing.T) {
	unavailable := apierrors.NewServiceUnavailable("restarting")
	getFails, statusFails := 1, 2
	fail := func(left *int) error {
		if *left > 0 {
			*left--
			return unavailable
		}
		return nil
	}
	funcs := &interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := fail(&getFails); err != nil {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if err := fail(&statusFails); err != nil {
				return err
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	if err := NewExperimentHandler(c).HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch, Deleted: true}); err != nil {
		t.Fatal(err)
	}
	if exp := getExperiment(t, c, testExpA); !isDisabled(exp) || exp.Status.Phase != experimentalv1.PhaseDisabled {
		t.Errorf("experiment enabled=%v phase=%s, want it disabled", exp.Spec.Enabled, exp.Status.Phase)
	}
}

func TestDisableStopsRetryingWhenTheRequestEnds(t *testing.T) {
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
			return apierrors.NewServiceUnavailable("down")
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewExperimentHandler(c).disableExperiment(ctx, client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if !apierrors.IsServiceUnavailable(err) {
		t.Errorf("disableExperiment = %v, want the last API error", err)
	}
}
