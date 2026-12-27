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
	"regexp"
	"strings"
	"testing"
)

func TestNamesFromBranches(t *testing.T) {
	tagForm := regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	for _, tc := range []struct{ branch, name, tag string }{
		{"feature/checkout-v2", "checkout-v2", "feature-checkout-v2"},
		{"bugfix/auth/token", "bugfix-auth-token", "bugfix-auth-token"},
		{"feature/JIRA-123", "jira-123", "feature-JIRA-123"},
		{"feat/#12", "feat-12", "feat--12"},
		{"fix_thing", "fix-thing", "fix_thing"},
		{"release/1.2", "release-1-2", "release-1.2"},
		{"a+b", "a-b", "a-b"},
		{"release@1", "release-1", "release-1"},
		{"#12", "12", "12"},
		{"caf\u00e9", "caf", "caf-"},
	} {
		if got := ShortNameFromBranch(tc.branch); got != tc.name || NameInvalid(got) != "" {
			t.Errorf("ShortNameFromBranch(%q) = %q, want %q", tc.branch, got, tc.name)
		}
		if got := ImageTagFromBranch(tc.branch); got != tc.tag || !tagForm.MatchString(got) {
			t.Errorf("ImageTagFromBranch(%q) = %q, want %q", tc.branch, got, tc.tag)
		}
	}
	if got := ShortNameFromBranch("feature/###"); got != "" {
		t.Errorf("a branch without letters or digits gives %q", got)
	}
	if got := ImageTagFromBranch(strings.Repeat("x", 200)); !tagForm.MatchString(got) || len(got) != 128 {
		t.Errorf("a long branch gives a tag of %d characters", len(got))
	}
}

func TestNameInvalid(t *testing.T) {
	for name, valid := range map[string]bool{
		"experiment-dyn-checkout-v2": true,
		"a":                          true,
		"":                           false,
		"experiment-dyn-JIRA-9":      false,
		"experiment-dyn-fix_thing":   false,
		"experiment-dyn-v1.2":        false,
		"experiment-dyn-":            false,
	} {
		if got := NameInvalid(name); (got == "") != valid {
			t.Errorf("NameInvalid(%q) = %q, want valid %v", name, got, valid)
		}
	}
}

func TestBaselineSelectorTakesPrefixedKeys(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		valid      bool
	}{
		{"app.kubernetes.io/name", "checkout", true},
		{"Tier", "Web", true},
		{"bad prefix/name", "x", false},
		{"a/b/c", "x", false},
		{"tier", strings.Repeat("x", 64), false},
	} {
		err := ValidateBaselineSelector(map[string]string{tc.key: tc.value})
		if (err == nil) != tc.valid {
			t.Errorf("%s=%s: %v, want valid %v", tc.key, tc.value, err, tc.valid)
		}
	}
}
