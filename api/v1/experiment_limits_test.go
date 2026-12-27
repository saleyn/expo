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
	"strings"
	"testing"
)

func TestNameTooLong(t *testing.T) {
	for _, tc := range []struct {
		length   int
		workload WorkloadType
		tooLong  bool
	}{
		{MaxNameLength, WorkloadTypeDeployment, false},
		{MaxNameLength + 1, WorkloadTypeDeployment, true},
		{MaxStatefulSetNameLength, WorkloadTypeStatefulSet, false},
		{MaxStatefulSetNameLength + 1, WorkloadTypeStatefulSet, true},
	} {
		msg := NameTooLong(strings.Repeat("a", tc.length), tc.workload)
		if (msg != "") != tc.tooLong {
			t.Errorf("NameTooLong(%d, %s) = %q, want too long %v", tc.length, tc.workload, msg, tc.tooLong)
		}
	}
}

func TestTTLInvalid(t *testing.T) {
	if msg := TTLInvalid(&ExperimentSpec{}); msg != "" {
		t.Errorf("unset TTL: %q", msg)
	}
	for ttl, invalid := range map[string]bool{
		"7d": false, "1h30m": false, "60s": false,
		"7days": true, "1w": true, "": true, "-1h": true, "0s": true,
	} {
		if msg := TTLInvalid(&ExperimentSpec{TTL: &ttl}); (msg != "") != invalid {
			t.Errorf("TTLInvalid(%q) = %q, want invalid %v", ttl, msg, invalid)
		}
	}
}

func TestRepositoryMatches(t *testing.T) {
	if !RepositoryMatches(&ExperimentSpec{}, "any/repo") {
		t.Error("an experiment without a repository rejects an event")
	}
	for _, repo := range []string{"team/shop", "Team/Shop", "https://github.com/team/shop",
		"https://github.com/team/shop.git/", "git@github.com:team/shop.git"} {
		spec := &ExperimentSpec{Repository: &repo}
		if !RepositoryMatches(spec, "team/shop") {
			t.Errorf("%q does not match team/shop", repo)
		}
		if RepositoryMatches(spec, "team/billing") {
			t.Errorf("%q matches team/billing", repo)
		}
	}
}
