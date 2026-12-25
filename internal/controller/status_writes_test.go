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
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestUnchangedPassWritesNoStatus checks that a pass that finds nothing new
// writes no status, also when a condition is False for part of the pass.
func TestUnchangedPassWritesNoStatus(t *testing.T) {
	writes := 0
	f := newTransitionFixture(t, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object,
			opts ...client.SubResourceUpdateOption) error {
			if _, ok := obj.(*experimentalv1.Experiment); ok {
				writes++
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})

	check := func(name, reason string) {
		t.Helper()
		_, before := f.reconcile(reason)
		// Conditions store whole seconds, so a new transition time shows only
		// after the clock has moved on.
		time.Sleep(1100 * time.Millisecond)
		writes = 0
		_, after := f.reconcile(reason)
		if writes != 0 {
			t.Errorf("%s: an unchanged pass wrote the status %d times", name, writes)
		}
		for _, cond := range after.Status.Conditions {
			old := meta.FindStatusCondition(before.Status.Conditions, cond.Type)
			if old == nil || !old.LastTransitionTime.Equal(&cond.LastTransitionTime) {
				t.Errorf("%s: %s has a new transition time without a transition", name, cond.Type)
			}
		}
	}
	check("failing", reasonParentNotAccepted)
	f.accept(metav1.ConditionTrue)
	f.runPods()
	check("ready", "")
}

func TestKeepTransitionTimes(t *testing.T) {
	old, now := metav1.NewTime(time.Unix(1000, 0)), metav1.NewTime(time.Unix(2000, 0))
	before := []metav1.Condition{
		{Type: "Same", Status: metav1.ConditionTrue, LastTransitionTime: old},
		{Type: "Changed", Status: metav1.ConditionTrue, LastTransitionTime: old},
	}
	after := []metav1.Condition{
		{Type: "Same", Status: metav1.ConditionTrue, LastTransitionTime: now},
		{Type: "Changed", Status: metav1.ConditionFalse, LastTransitionTime: now},
		{Type: "Added", Status: metav1.ConditionTrue, LastTransitionTime: now},
	}
	keepTransitionTimes(after, before)
	for i, want := range []metav1.Time{old, now, now} {
		if !after[i].LastTransitionTime.Equal(&want) {
			t.Errorf("%s: transition time = %v, want %v", after[i].Type, after[i].LastTransitionTime, want)
		}
	}
}
