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
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	expometrics "github.com/saleyn/expo/internal/metrics"
)

// TestBranchDeleteCountsOneDisablePerProvider drives a branch deletion through
// a handler labelled with a provider and checks one increment per disabled
// experiment, with that provider on the series.
func TestBranchDeleteCountsOneDisablePerProvider(t *testing.T) {
	c := newFakeClient(t, nil, newExperiment("experiment-dyn-gone", checkoutBranch, nil))
	h := NewExperimentHandler(c).ForProvider("gitlab")

	counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonBranchDelete, "gitlab")
	before := testutil.ToFloat64(counter)

	if err := h.HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch, Deleted: true}); err != nil {
		t.Fatalf("HandlePush: %v", err)
	}
	if got := testutil.ToFloat64(counter); got != before+1 {
		t.Fatalf("branch_delete count = %v, want %v", got, before+1)
	}
}

// TestMergeCountsOneDisable drives a merge through a github-labelled handler.
// It also checks that a repeated merge on the already disabled experiment adds
// no increment, because it changes nothing.
func TestMergeCountsOneDisable(t *testing.T) {
	onMerge := true
	c := newFakeClient(t, nil, newExperiment("experiment-dyn-merge", checkoutBranch, &onMerge))
	h := NewExperimentHandler(c).ForProvider("github")

	counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonMerge, "github")
	before := testutil.ToFloat64(counter)

	merged := &PullRequestEvent{
		Action:      actionClosed,
		PullRequest: PullRequest{Head: Branch{Ref: checkoutBranch}, Merged: true},
	}
	if err := h.HandlePullRequest(merged); err != nil {
		t.Fatalf("HandlePullRequest: %v", err)
	}
	if got := testutil.ToFloat64(counter); got != before+1 {
		t.Fatalf("merge count = %v, want %v", got, before+1)
	}

	if err := h.HandlePullRequest(merged); err != nil {
		t.Fatalf("second HandlePullRequest: %v", err)
	}
	if got := testutil.ToFloat64(counter); got != before+1 {
		t.Fatalf("merge count after repeat = %v, want %v", got, before+1)
	}
}
