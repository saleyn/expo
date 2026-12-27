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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// capturingHandler keeps the last event of each kind it receives.
type capturingHandler struct {
	push *PushEvent
	pr   *PullRequestEvent
}

func (h *capturingHandler) HandlePush(e *PushEvent) error { h.push = e; return nil }

func (h *capturingHandler) HandlePullRequest(e *PullRequestEvent) error { h.pr = e; return nil }

// deliver sends body as a signed event of the provider and returns the
// response.
func deliver(t *testing.T, h Handler, provider, event, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook/"+provider, strings.NewReader(body))
	switch provider {
	case providerGitHub:
		req.Header.Set("X-Hub-Signature-256", githubSignature(body))
		req.Header.Set("X-GitHub-Event", event)
	case providerGitLab:
		req.Header.Set("X-Gitlab-Token", testWebhookSecret)
		req.Header.Set("X-Gitlab-Event", event)
	case providerGitea:
		req.Header.Set("X-Gitea-Signature", giteaSignature(body))
		req.Header.Set("X-Gitea-Event", event)
	}
	return serve(t, newTestServer(provider, h), req)
}

// payloadRepo is the repository of the payloads below.
const payloadRepo = "team/shop"

// Payloads in each provider's own format, trimmed to the fields that matter.
const (
	gitlabDeleteBody = `{"object_kind":"push","ref":"refs/heads/feature/x",` +
		`"before":"95790bf891e76fee5e1747ab589903a6a1f80f22","after":"` + zeroSHA + `",` +
		`"project":{"name":"shop","path_with_namespace":"team/shop"}}`
	gitlabPushBody = `{"object_kind":"push","ref":"refs/heads/feature/x",` +
		`"after":"da1560886d4f094c3e6c9ef40349f7d38b5d27d7","project":{"path_with_namespace":"team/shop"}}`
	gitlabMRBody = `{"object_kind":"merge_request","project":{"path_with_namespace":"team/shop"},` +
		`"object_attributes":{"action":"%s","state":"%s","source_branch":"feature/x"}}`
	giteaDeleteBody = `{"ref":"feature/x","ref_type":"%s","repository":{"full_name":"team/shop"}}`
	githubMergeBody = `{"action":"closed","repository":{"full_name":"team/shop"},` +
		`"pull_request":{"merged":%s,"head":{"ref":"feature/x"}}}`
	githubZeroBody = `{"ref":"refs/heads/feature/x","after":"` + zeroSHA + `"}`
)

func TestGitLabPushDeletionIsRecognized(t *testing.T) {
	h := &capturingHandler{}
	expectStatus(t, deliver(t, h, providerGitLab, testGitLabPushHook, gitlabDeleteBody), http.StatusOK)
	if h.push == nil || !h.push.Deleted || h.push.Repository.FullName != payloadRepo ||
		BranchFromRef(h.push.Ref) != "feature/x" {
		t.Fatalf("push = %+v, want a deletion of feature/x in team/shop", h.push)
	}
	expectStatus(t, deliver(t, h, providerGitLab, testGitLabPushHook, gitlabPushBody), http.StatusOK)
	if h.push.Deleted {
		t.Error("a GitLab push with commits reads as a deletion")
	}
}

func TestGitLabMergeRequestActions(t *testing.T) {
	for _, tc := range []struct {
		action         string
		closed, merged bool
	}{
		{"merge", true, true},
		{"close", true, false},
		{"open", false, false},
	} {
		h := &capturingHandler{}
		body := strings.ReplaceAll(gitlabMRBody, "%s", tc.action)
		expectStatus(t, deliver(t, h, providerGitLab, testGitLabMRHook, body), http.StatusOK)
		if h.pr == nil || (h.pr.Action == actionClosed) != tc.closed || h.pr.PullRequest.Merged != tc.merged ||
			h.pr.PullRequest.Head.Ref != "feature/x" || h.pr.Repository.FullName != payloadRepo {
			t.Errorf("%s: event = %+v, want closed %v merged %v", tc.action, h.pr, tc.closed, tc.merged)
		}
	}
}

func TestGiteaDeleteAndPullRequestEvents(t *testing.T) {
	h := &capturingHandler{}
	branch := strings.Replace(giteaDeleteBody, "%s", refTypeBranch, 1)
	expectStatus(t, deliver(t, h, providerGitea, giteaEventDelete, branch), http.StatusOK)
	if h.push == nil || !h.push.Deleted || h.push.Ref != "refs/heads/feature/x" {
		t.Fatalf("push = %+v, want a deletion of refs/heads/feature/x", h.push)
	}

	tagHandler := &capturingHandler{}
	counter := expometrics.GitWebhookEvents.WithLabelValues(providerGitea, expometrics.ResultIgnored)
	before := testutil.ToFloat64(counter)
	tag := strings.Replace(giteaDeleteBody, "%s", "tag", 1)
	expectStatus(t, deliver(t, tagHandler, providerGitea, giteaEventDelete, tag), http.StatusOK)
	if tagHandler.push != nil || testutil.ToFloat64(counter) != before+1 {
		t.Errorf("a deleted tag reached the handler (%+v) or was not counted as ignored", tagHandler.push)
	}
	expectStatus(t, deliver(t, h, providerGitea, giteaEventDelete, "{"), http.StatusBadRequest)

	merged := strings.Replace(githubMergeBody, "%s", "true", 1)
	expectStatus(t, deliver(t, h, providerGitea, testPREvent, merged), http.StatusOK)
	if h.pr == nil || !h.pr.PullRequest.Merged {
		t.Errorf("pull request = %+v, want a merge", h.pr)
	}
}

func TestPushDeletionByZeroCommit(t *testing.T) {
	h := &capturingHandler{}
	expectStatus(t, deliver(t, h, providerGitHub, testPushEvent, githubZeroBody), http.StatusOK)
	if h.push == nil || !h.push.Deleted {
		t.Errorf("push = %+v, want a deletion", h.push)
	}
}

func TestOversizedBodyIsRejectedUnread(t *testing.T) {
	h := &recordingHandler{}
	body := strings.Repeat("x", maxBodyBytes+1)
	rec := deliver(t, h, providerGitHub, testPushEvent, body)
	expectStatus(t, rec, http.StatusRequestEntityTooLarge)
	if h.pushes != 0 {
		t.Error("an oversized body reached the handler")
	}
}

func TestOnlyMergedPullRequestsDisable(t *testing.T) {
	onMerge := true
	c := newFakeClient(t, nil, newExperiment(testExpA, checkoutBranch, &onMerge))
	h := NewExperimentHandler(c)
	closed := &PullRequestEvent{Action: actionClosed, PullRequest: PullRequest{Head: Branch{Ref: checkoutBranch}}}
	if err := h.HandlePullRequest(closed); err != nil {
		t.Fatal(err)
	}
	if isDisabled(getExperiment(t, c, testExpA)) {
		t.Fatal("a pull request closed without merging disabled the experiment")
	}
	closed.PullRequest.Merged = true
	if err := h.HandlePullRequest(closed); err != nil {
		t.Fatal(err)
	}
	if !isDisabled(getExperiment(t, c, testExpA)) {
		t.Error("a merged pull request left the experiment enabled")
	}
}

func TestEventsApplyOnlyToTheirRepositoryAndProvider(t *testing.T) {
	scoped := func(name, repo, provider string) *experimentalv1.Experiment {
		exp := newExperiment(name, checkoutBranch, nil)
		if repo != "" {
			exp.Spec.Repository = new(repo)
		}
		if provider != "" {
			exp.Spec.GitProvider = new(provider)
		}
		return exp
	}
	c := newFakeClient(t, nil,
		scoped("experiment-dyn-any", "", ""),
		scoped("experiment-dyn-same", "https://GitLab.example.com/Team/Shop.git", ""),
		scoped("experiment-dyn-other-repo", "team/billing", ""),
		scoped("experiment-dyn-gitlab", "", providerGitLab),
		scoped("experiment-dyn-github", "", providerGitHub),
	)
	h := NewExperimentHandler(c).ForProvider(providerGitLab)
	if err := h.HandlePush(&PushEvent{Ref: "refs/heads/" + checkoutBranch, Deleted: true,
		Repository: Repository{FullName: payloadRepo}}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"experiment-dyn-any": true, "experiment-dyn-same": true, "experiment-dyn-gitlab": true,
		"experiment-dyn-other-repo": false, "experiment-dyn-github": false,
	} {
		if got := isDisabled(getExperiment(t, c, name)); got != want {
			t.Errorf("%s disabled = %v, want %v", name, got, want)
		}
	}
}

// updateReview wraps an update of before to after in an admission review.
func updateReview(t *testing.T, before, after *experimentalv1.Experiment) *admissionv1.AdmissionReview {
	t.Helper()
	return &admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{
		Operation: admissionv1.Update, Name: after.Name, Namespace: testNamespace,
		Object:    runtime.RawExtension{Raw: mustJSON(t, after)},
		OldObject: runtime.RawExtension{Raw: mustJSON(t, before)},
	}}
}

// TestUpdatesOfExperimentsBeyondPolicy checks that an experiment the policy
// no longer allows can still be deleted, relabelled and disabled, but not
// changed otherwise.
func TestUpdatesOfExperimentsBeyondPolicy(t *testing.T) {
	experimentalv1.SetMaxTrafficPercent(20)
	t.Cleanup(func() { experimentalv1.SetMaxTrafficPercent(0) })
	stored := &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: "experiment-dyn-" + strings.Repeat("x", 60), Namespace: testNamespace},
		Spec: experimentalv1.ExperimentSpec{
			Branch: testBranch, WorkloadType: experimentalv1.WorkloadTypeDeployment,
			Traffic: experimentalv1.TrafficModeSplit, Host: new("checkout.example.com"),
			TrafficPercent: new(int32(50)),
		},
	}
	v := NewAdmissionValidator(nil)
	change := func(mutate func(*experimentalv1.Experiment)) *experimentalv1.Experiment {
		e := stored.DeepCopy()
		mutate(e)
		return e
	}
	for _, tc := range []struct {
		name    string
		after   *experimentalv1.Experiment
		allowed bool
	}{
		{"finalizer removed", change(func(e *experimentalv1.Experiment) { e.Finalizers = nil }), true},
		{"being deleted", change(func(e *experimentalv1.Experiment) {
			now := metav1.Now()
			e.DeletionTimestamp = &now
			e.Spec.Branch = "other"
		}), true},
		{"disabled", change(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) }), true},
		{"enabled", change(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(true) }), false},
		{"disabled and changed", change(func(e *experimentalv1.Experiment) {
			e.Spec.Enabled = new(false)
			e.Spec.TrafficPercent = new(int32(60))
		}), false},
		{"percent changed", change(func(e *experimentalv1.Experiment) {
			e.Spec.TrafficPercent = new(int32(10))
		}), true},
	} {
		resp := v.ValidateExperiment(updateReview(t, stored, tc.after))
		if resp.Allowed != tc.allowed {
			t.Errorf("%s: allowed = %v, want %v: %s", tc.name, resp.Allowed, tc.allowed, resp.Result.Message)
		}
	}
}

func TestAdmissionChecksNameLengthAndTTL(t *testing.T) {
	exp := func(name string, workload experimentalv1.WorkloadType, ttl string) *experimentalv1.Experiment {
		e := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
			Spec:       experimentalv1.ExperimentSpec{Branch: testBranch, WorkloadType: workload},
		}
		if ttl != "" {
			e.Spec.TTL = new(ttl)
		}
		return e
	}
	fits := "experiment-dyn-" + strings.Repeat("a", experimentalv1.MaxNameLength-15)
	stsFits := fits[:experimentalv1.MaxStatefulSetNameLength]
	for _, tc := range []struct {
		name    string
		exp     *experimentalv1.Experiment
		reason  string
		allowed bool
	}{
		{"longest Deployment name", exp(fits, experimentalv1.WorkloadTypeDeployment, ""), "", true},
		{"Deployment name too long", exp(fits+"a", experimentalv1.WorkloadTypeDeployment, ""),
			expometrics.AdmissionReasonName, false},
		{"longest StatefulSet name", exp(stsFits, experimentalv1.WorkloadTypeStatefulSet, ""), "", true},
		{"StatefulSet name too long", exp(stsFits+"a", experimentalv1.WorkloadTypeStatefulSet, ""),
			expometrics.AdmissionReasonName, false},
		{"valid TTL", exp(stsFits, experimentalv1.WorkloadTypeDeployment, "7d"), "", true},
		{"misspelled TTL", exp(stsFits, experimentalv1.WorkloadTypeDeployment, "7days"),
			expometrics.AdmissionReasonTTL, false},
		{"negative TTL", exp(stsFits, experimentalv1.WorkloadTypeDeployment, "-1h"),
			expometrics.AdmissionReasonTTL, false},
	} {
		result, reason := expometrics.AdmissionAllowed, expometrics.AdmissionReasonNone
		if !tc.allowed {
			result, reason = expometrics.AdmissionDenied, tc.reason
		}
		counter := expometrics.AdmissionReviews.WithLabelValues(result, reason)
		before := testutil.ToFloat64(counter)
		resp := NewAdmissionValidator(nil).ValidateExperiment(reviewOf(mustJSON(t, tc.exp)))
		if resp.Allowed != tc.allowed {
			t.Errorf("%s: allowed = %v, want %v: %s", tc.name, resp.Allowed, tc.allowed, resp.Result.Message)
		}
		if got := testutil.ToFloat64(counter); got != before+1 {
			t.Errorf("%s: %s/%s count = %v, want %v", tc.name, result, reason, got, before+1)
		}
	}
}

// TestUndecodableOldObjectIsCheckedInFull checks that an update whose old
// object cannot be read gets the full check rather than a pass.
func TestUndecodableOldObjectIsCheckedInFull(t *testing.T) {
	bad := &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: "not-prefixed", Namespace: testNamespace},
		Spec:       experimentalv1.ExperimentSpec{Branch: testBranch, WorkloadType: experimentalv1.WorkloadTypeDeployment},
	}
	review := updateReview(t, bad, bad)
	review.Request.OldObject.Raw = []byte("{")
	if resp := NewAdmissionValidator(nil).ValidateExperiment(review); resp.Allowed {
		t.Error("an update with an unreadable old object passed without a check")
	}
}

func TestUnhandledGitLabEventIsIgnored(t *testing.T) {
	h := &capturingHandler{}
	expectStatus(t, deliver(t, h, providerGitLab, "Tag Push Hook", gitlabPushBody), http.StatusOK)
	if h.push != nil || h.pr != nil {
		t.Error("a GitLab tag push reached the handler")
	}
}
