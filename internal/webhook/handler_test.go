/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package webhook

import (
	"testing"
)

func TestBranchFromRef(t *testing.T) {
	tests := []struct {
		ref      string
		expected string
	}{
		{
			ref:      "refs/heads/feature/checkout-v2",
			expected: checkoutBranch,
		},
		{
			ref:      "refs/heads/main",
			expected: mainBranch,
		},
		{
			ref:      "refs/heads/bugfix/auth-leak",
			expected: "bugfix/auth-leak",
		},
		{
			ref:      checkoutBranch,
			expected: checkoutBranch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			result := BranchFromRef(tt.ref)
			if result != tt.expected {
				t.Errorf("BranchFromRef(%q) = %q, want %q", tt.ref, result, tt.expected)
			}
		})
	}
}

func TestBranchMatches(t *testing.T) {
	tests := []struct {
		branch   string
		pattern  string
		expected bool
	}{
		{
			branch:   checkoutBranch,
			pattern:  checkoutBranch,
			expected: true,
		},
		{
			branch:   checkoutBranch,
			pattern:  wildcardBranch,
			expected: true,
		},
		{
			branch:   "feature/complex/path",
			pattern:  wildcardBranch,
			expected: true,
		},
		{
			branch:   "bugfix/auth",
			pattern:  wildcardBranch,
			expected: false,
		},
		{
			branch:   "feature/checkout",
			pattern:  mainBranch,
			expected: false,
		},
		{
			branch:   mainBranch,
			pattern:  mainBranch,
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.branch+"/"+tt.pattern, func(t *testing.T) {
			result := BranchMatches(tt.branch, tt.pattern)
			if result != tt.expected {
				t.Errorf("BranchMatches(%q, %q) = %v, want %v", tt.branch, tt.pattern, result, tt.expected)
			}
		})
	}
}

func TestPushEventParsing(t *testing.T) {
	event := &PushEvent{
		Repository: Repository{
			FullName: "mycompany/api",
		},
		Ref:     "refs/heads/feature/test",
		Deleted: true,
		Created: false,
	}

	if event.Deleted != true {
		t.Error("Expected Deleted to be true")
	}

	branch := BranchFromRef(event.Ref)
	if branch != "feature/test" {
		t.Errorf("Expected branch 'feature/test', got '%s'", branch)
	}
}

func TestPullRequestEventParsing(t *testing.T) {
	event := &PullRequestEvent{
		Repository: Repository{
			FullName: "mycompany/api",
		},
		Action: actionClosed,
		PullRequest: PullRequest{
			Head: Branch{
				Ref: checkoutBranch,
			},
			State: actionClosed,
		},
	}

	if event.Action != actionClosed {
		t.Errorf("Expected action 'closed', got '%s'", event.Action)
	}

	if event.PullRequest.Head.Ref != checkoutBranch {
		t.Errorf("Expected branch 'feature/checkout-v2', got '%s'", event.PullRequest.Head.Ref)
	}
}

func TestGitLabMergeRequestEventParsing(t *testing.T) {
	event := &PullRequestEvent{
		Repository: Repository{
			FullName: "mycompany/api",
		},
		Action: "merge",
		PullRequest: PullRequest{
			Head: Branch{
				Ref: checkoutBranch,
			},
			State: "merged",
		},
	}

	if event.PullRequest.Head.Ref != checkoutBranch {
		t.Errorf("Expected branch 'feature/checkout-v2', got '%s'", event.PullRequest.Head.Ref)
	}

	if event.PullRequest.State != "merged" {
		t.Errorf("Expected state 'merged', got '%s'", event.PullRequest.State)
	}
}

func TestGiteaPushEventParsing(t *testing.T) {
	event := &PushEvent{
		Repository: Repository{
			FullName: "mycompany/api",
		},
		Ref:     "refs/heads/feature/test",
		Deleted: false,
		Created: true,
	}

	if event.Created != true {
		t.Error("Expected Created to be true")
	}

	branch := BranchFromRef(event.Ref)
	if branch != "feature/test" {
		t.Errorf("Expected branch 'feature/test', got '%s'", branch)
	}
}
