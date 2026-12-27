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

package v1

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const stopBranch = "feature/stop"

func TestStopCause(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	merged := func(e *Experiment) {
		e.Status.AutoDisabled = &AutoDisabled{Reason: StopMerge, Branch: stopBranch, Time: metav1.NewTime(now)}
	}
	restarted := func(at string) func(*Experiment) {
		return func(e *Experiment) {
			merged(e)
			e.Annotations = map[string]string{AnnotationRestartedAt: at}
		}
	}
	ttl := func(v string) func(*Experiment) { return func(e *Experiment) { e.Spec.TTL = &v } }
	for _, tc := range []struct {
		name   string
		mutate func(*Experiment)
		want   StopCause
	}{
		{"nothing set", func(*Experiment) {}, ""},
		{"enabled", func(e *Experiment) { e.Spec.Enabled = new(true) }, ""},
		{"disabled", func(e *Experiment) { e.Spec.Enabled = new(false) }, StopDisabled},
		{"TTL running", ttl("3h"), ""},
		{"TTL ended", ttl("1h"), StopTTL},
		{"TTL that does not parse", ttl("7days"), ""},
		{"negative TTL is a spec error", ttl("-1h"), ""},
		{"merged", merged, StopMerge},
		{"merged, enabled applied again", func(e *Experiment) { merged(e); e.Spec.Enabled = new(true) }, StopMerge},
		{"merged, then another branch", func(e *Experiment) { merged(e); e.Spec.Branch = "feature/next" }, ""},
		{"restarted before the merge", restarted("2026-05-01T11:59:59Z"), StopMerge},
		{"restarted at the merge", restarted("2026-05-01T12:00:00Z"), ""},
		{"restart time that does not parse", restarted("yes"), StopMerge},
	} {
		exp := &Experiment{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour))},
			Spec: ExperimentSpec{Branch: stopBranch}}
		tc.mutate(exp)
		if got := exp.StopCause(now); got != tc.want {
			t.Errorf("%s: StopCause = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestRestartAndEventOrder checks that the later of a restart and a git event
// wins, whatever the clocks of the user and of the manager say.
func TestRestartAndEventOrder(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 900, time.UTC)
	for _, skew := range []time.Duration{0, -time.Hour, time.Hour} {
		exp := &Experiment{Spec: ExperimentSpec{Branch: stopBranch, Enabled: new(false)}}
		exp.Restart(now.Add(skew))
		if !*exp.Spec.Enabled || exp.Annotations != nil {
			t.Fatalf("Restart without a record: enabled %v, annotations %v", *exp.Spec.Enabled, exp.Annotations)
		}
		for i := range 2 {
			exp.RecordAutoDisabled(StopBranchDelete, now)
			if got := exp.StopCause(now); got != StopBranchDelete {
				t.Errorf("skew %v, event %d: StopCause = %q, want %s", skew, i, got, StopBranchDelete)
			}
			exp.Restart(now.Add(skew))
			if got := exp.StopCause(now); got != "" {
				t.Errorf("skew %v, restart %d: StopCause = %q, want none", skew, i, got)
			}
		}
	}
}

func TestAutoDisabledMessage(t *testing.T) {
	for reason, want := range map[StopCause]string{
		StopMerge:        "Auto-disabled: branch 'feature/stop' was merged",
		StopBranchDelete: "Auto-disabled: branch 'feature/stop' was deleted",
	} {
		record := &AutoDisabled{Reason: reason, Branch: stopBranch}
		if got := record.Message(); got != want {
			t.Errorf("%s: Message = %q, want %q", reason, got, want)
		}
	}
}

func TestAutoDisabledCopyIsIndependent(t *testing.T) {
	status := &ExperimentStatus{AutoDisabled: &AutoDisabled{Reason: StopMerge, Branch: stopBranch}}
	copied, record := status.DeepCopy(), status.AutoDisabled.DeepCopy()
	status.AutoDisabled.Branch = "changed"
	if copied.AutoDisabled.Branch != stopBranch || record.Branch != stopBranch {
		t.Errorf("copies = %+v and %+v, want the original branch", copied.AutoDisabled, record)
	}
	if (*AutoDisabled)(nil).DeepCopy() != nil {
		t.Error("a copy of no record is not nil")
	}
}
