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
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestGitEventRecordsTheStop checks that an event leaves the spec alone, that a
// later one keeps the first record, and that a disabled experiment gets none.
func TestGitEventRecordsTheStop(t *testing.T) {
	const off = "experiment-dyn-off"
	disabled := newExperiment(off, checkoutBranch, new(true))
	disabled.Spec.Enabled = new(false)
	c := newFakeClient(t, nil, newExperiment(testExpA, checkoutBranch, new(true)), disabled)
	h := NewExperimentHandler(c)
	if err := h.disableExperimentsOnMerge(context.Background(), checkoutBranch, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.disableExperimentsForBranch(context.Background(), checkoutBranch, ""); err != nil {
		t.Fatal(err)
	}
	exp := getExperiment(t, c, testExpA)
	if exp.Spec.Enabled == nil || !*exp.Spec.Enabled {
		t.Errorf("spec.enabled = %v, want it left true", exp.Spec.Enabled)
	}
	if exp.Status.AutoDisabled == nil || exp.Status.AutoDisabled.Reason != experimentalv1.StopMerge {
		t.Errorf("record = %+v, want the merge", exp.Status.AutoDisabled)
	}
	if exp := getExperiment(t, c, off); exp.Status.AutoDisabled != nil {
		t.Errorf("record = %+v on an experiment the user disabled", exp.Status.AutoDisabled)
	}
}

// TestStopIsReportedWhenItsAnswerIsLost checks that a write that landed
// although its answer is an error still counts as the one that stopped the
// experiment.
func TestStopIsReportedWhenItsAnswerIsLost(t *testing.T) {
	lost := false
	c := newFakeClient(t, &interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if err := c.SubResource(sub).Update(ctx, obj, opts...); err != nil || lost {
				return err
			}
			lost = true
			return apierrors.NewTimeoutError("answer lost", 0)
		},
	}, newExperiment(testExpA, checkoutBranch, nil))
	ran, err := NewExperimentHandler(c).disableExperiment(context.Background(),
		client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if err != nil || !ran {
		t.Errorf("disableExperiment = %v, %v; want the transition reported", ran, err)
	}
}

// TestEventForAFormerBranchIsIgnored checks an experiment that moves to another
// branch between the list and the read before the write.
func TestEventForAFormerBranchIsIgnored(t *testing.T) {
	c := newFakeClient(t, nil, newExperiment(testExpA, mainBranch, nil))
	ran, err := NewExperimentHandler(c).disableExperiment(context.Background(),
		client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if err != nil || ran {
		t.Errorf("disableExperiment = %v, %v; want nothing done", ran, err)
	}
	if isDisabled(getExperiment(t, c, testExpA)) {
		t.Error("an event for the former branch stopped the experiment")
	}
}
