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
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Expo stops an experiment by itself when its TTL ends, its branch is merged or
// its branch is deleted. It never writes spec.enabled to do so, because the
// spec belongs to whoever applies it. A GitOps tool with self-heal, a Helm
// upgrade and expo apply all send enabled: true again, since that is what their
// source says. Each of them would restart an experiment that Expo stopped
// through the spec, and Expo and a self-healing tool would undo each other
// without end.
//
// The reason for a stop is kept where none of them writes:
//   - A merge or a deletion is an event that nothing in the cluster shows
//     afterwards, so status.autoDisabled records it.
//   - The end of the TTL follows from the creation time and spec.ttl, so it is
//     computed each time. A record of it could only disagree with the spec, for
//     example after ttl was raised.

// AnnotationRestartedAt holds the time, in RFC 3339, at which a user restarted
// an experiment that Expo had stopped. expo enable sets it. It is an annotation
// and not a status field because users have no write access to the status, and
// because tools that apply manifests leave annotations they do not know alone.
const AnnotationRestartedAt = "expo.aleynikov.org/restarted-at"

// StopCause says why an experiment does not run. It is empty for one that does.
type StopCause string

const (
	// StopDisabled means that spec.enabled is false.
	StopDisabled StopCause = "disabled"
	// StopTTL means that spec.ttl has passed since the creation.
	StopTTL StopCause = "ttl"
	// StopMerge means that the branch was merged, with disableOnMerge set.
	StopMerge StopCause = "merge"
	// StopBranchDelete means that the branch was deleted.
	StopBranchDelete StopCause = "branch_delete"
)

// AutoDisabled records the git event that stopped an experiment.
type AutoDisabled struct {
	// Reason is the event: merge or branch_delete
	// +kubebuilder:validation:Enum=merge;branch_delete
	Reason StopCause `json:"reason"`

	// Branch is the branch the event was for. The record has no effect once
	// spec.branch names another one.
	Branch string `json:"branch"`

	// Time is when the event stopped the experiment
	Time metav1.Time `json:"time"`
}

// Message describes the stop for status.message.
func (a *AutoDisabled) Message() string {
	event := "merged"
	if a.Reason == StopBranchDelete {
		event = "deleted"
	}
	return fmt.Sprintf("Auto-disabled: branch '%s' was %s", a.Branch, event)
}

// StopCause returns why exp must not run at now, or "" when it must run. This
// is the one place that decides it. spec.enabled alone does not: it reads true
// for an experiment that Expo stopped.
func (exp *Experiment) StopCause(now time.Time) StopCause {
	switch {
	case exp.Spec.Enabled != nil && !*exp.Spec.Enabled:
		return StopDisabled
	case exp.AutoDisabledInForce():
		return exp.Status.AutoDisabled.Reason
	case exp.TTLExpired(now):
		return StopTTL
	}
	return ""
}

// AutoDisabledInForce reports whether status.autoDisabled still stops exp. It
// ends when the experiment moves to another branch, which the event says
// nothing about, and when a user restarts the experiment after the event.
func (exp *Experiment) AutoDisabledInForce() bool {
	record := exp.Status.AutoDisabled
	if record == nil || record.Branch != exp.Spec.Branch {
		return false
	}
	restarted, ok := exp.restartedAt()
	return !ok || restarted.Before(record.Time.Time)
}

// RecordAutoDisabled stops exp for a git event on its branch at now. The record
// is dated after an earlier restart even when the clock that wrote the restart
// runs ahead of this one, or the event would have no effect.
func (exp *Experiment) RecordAutoDisabled(reason StopCause, now time.Time) {
	if restarted, ok := exp.restartedAt(); ok && !now.After(restarted) {
		now = restarted
	}
	// The API server stores whole seconds, so a full second is added to
	// stay after a restart in the same second.
	exp.Status.AutoDisabled = &AutoDisabled{
		Reason: reason, Branch: exp.Spec.Branch, Time: metav1.NewTime(now.Truncate(time.Second).Add(time.Second)),
	}
}

// Restart lets exp run again after a stop by a user or a git event. It dates
// the restart no earlier than the recorded event, whose clock can run ahead. An
// expired TTL still stops exp: only a longer spec.ttl changes that.
func (exp *Experiment) Restart(now time.Time) {
	if exp.Spec.Enabled != nil {
		exp.Spec.Enabled = new(true)
	}
	record := exp.Status.AutoDisabled
	if record == nil {
		return
	}
	if now.Before(record.Time.Time) {
		now = record.Time.Time
	}
	if exp.Annotations == nil {
		exp.Annotations = map[string]string{}
	}
	exp.Annotations[AnnotationRestartedAt] = now.UTC().Format(time.RFC3339)
}

// restartedAt returns the time in AnnotationRestartedAt. A value that does not
// parse counts as no restart, so a typing error cannot start an experiment.
func (exp *Experiment) restartedAt() (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, exp.Annotations[AnnotationRestartedAt])
	return t, err == nil
}

// TTLExpired reports whether spec.ttl has passed since the creation of exp. It
// is false for a TTL that TTLInvalid reports: it is an error to show, not an
// end.
func (exp *Experiment) TTLExpired(now time.Time) bool {
	if exp.Spec.TTL == nil {
		return false
	}
	ttl, err := ParseTTL(*exp.Spec.TTL)
	return err == nil && ttl > 0 && now.After(exp.CreationTimestamp.Add(ttl))
}
