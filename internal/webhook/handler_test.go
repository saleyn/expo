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
			expected: "feature/checkout-v2",
		},
		{
			ref:      "refs/heads/main",
			expected: "main",
		},
		{
			ref:      "refs/heads/bugfix/auth-leak",
			expected: "bugfix/auth-leak",
		},
		{
			ref:      "feature/checkout-v2",
			expected: "feature/checkout-v2",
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
			branch:   "feature/checkout-v2",
			pattern:  "feature/checkout-v2",
			expected: true,
		},
		{
			branch:   "feature/checkout-v2",
			pattern:  "feature/*",
			expected: true,
		},
		{
			branch:   "feature/complex/path",
			pattern:  "feature/*",
			expected: true,
		},
		{
			branch:   "bugfix/auth",
			pattern:  "feature/*",
			expected: false,
		},
		{
			branch:   "feature/checkout",
			pattern:  "main",
			expected: false,
		},
		{
			branch:   "main",
			pattern:  "main",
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
		Action: "closed",
		PullRequest: PullRequest{
			Head: Branch{
				Ref: "feature/checkout-v2",
			},
			State: "closed",
		},
	}

	if event.Action != "closed" {
		t.Errorf("Expected action 'closed', got '%s'", event.Action)
	}

	if event.PullRequest.Head.Ref != "feature/checkout-v2" {
		t.Errorf("Expected branch 'feature/checkout-v2', got '%s'", event.PullRequest.Head.Ref)
	}
}
