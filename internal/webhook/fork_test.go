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
	"fmt"
	"net/http"
	"testing"
)

// TestForkMergeLeavesExperimentsRunning delivers a merge in each provider's
// format, from the repository itself and from a fork that has a branch of the
// same name.
func TestForkMergeLeavesExperimentsRunning(t *testing.T) {
	github := func(repo string) string {
		return fmt.Sprintf(`{"action":"closed","repository":{"full_name":"team/shop"},`+
			`"pull_request":{"merged":true,"head":{"ref":%q,"repo":%s}}}`, checkoutBranch, repo)
	}
	gitlab := func(source int) string {
		return fmt.Sprintf(`{"project":{"path_with_namespace":"team/shop"},"object_attributes":{"action":"merge",`+
			`"source_branch":%q,"source_project_id":%d,"target_project_id":7}}`, checkoutBranch, source)
	}
	const own, fork = `{"full_name":"Team/Shop"}`, `{"full_name":"outsider/shop"}`
	for _, tc := range []struct {
		name, provider, event, body string
		disabled                    bool
	}{
		{"github own", providerGitHub, testPREvent, github(own), true},
		{"github fork", providerGitHub, testPREvent, github(fork), false},
		{"github deleted fork", providerGitHub, testPREvent, github("null"), false},
		{"gitea own", providerGitea, testPREvent, github(own), true},
		{"gitea fork", providerGitea, testPREvent, github(fork), false},
		{"gitlab own", providerGitLab, testGitLabMRHook, gitlab(7), true},
		{"gitlab fork", providerGitLab, testGitLabMRHook, gitlab(8), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onMerge := true
			c := newFakeClient(t, nil, newExperiment(testExpA, checkoutBranch, &onMerge))
			h := NewExperimentHandler(c).ForProvider(tc.provider)
			expectStatus(t, deliver(t, h, tc.provider, tc.event, tc.body), http.StatusOK)
			if got := isDisabled(getExperiment(t, c, testExpA)); got != tc.disabled {
				t.Errorf("disabled = %v, want %v", got, tc.disabled)
			}
		})
	}
	h := &recordingHandler{}
	expectStatus(t, deliver(t, h, providerGitHub, testPREvent, github(`"text"`)), http.StatusBadRequest)
	if h.requests != 0 {
		t.Error("a malformed head repository reached the handler")
	}
}
