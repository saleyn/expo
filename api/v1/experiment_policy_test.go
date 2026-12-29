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
	"slices"
	"strings"
	"testing"
)

func TestImageNotAllowed(t *testing.T) {
	SetAllowedImageRegistries([]string{" ghcr.io/team/ ", "", "registry.example.com"})
	t.Cleanup(func() { SetAllowedImageRegistries(nil) })
	if got := GetAllowedImageRegistries(); !slices.Equal(got, []string{"ghcr.io/team", "registry.example.com"}) {
		t.Fatalf("prefixes = %v, want them trimmed and without empty entries", got)
	}

	for _, tc := range []struct {
		image   *string
		allowed bool
	}{
		{nil, true},
		{new("ghcr.io/team/app:1"), true},
		{new("registry.example.com/any/app@sha256:abc"), true},
		{new("ghcr.io/teamx/app:1"), false},
		{new("ghcr.io/team"), false},
		{new("docker.io/library/nginx"), false},
	} {
		spec := &ExperimentSpec{Image: tc.image}
		msg := ImageNotAllowed(spec, GetAllowedImageRegistries())
		if (msg == "") != tc.allowed {
			t.Errorf("ImageNotAllowed(%v) = %q, want allowed %v", tc.image, msg, tc.allowed)
		}
		if msg != "" && !strings.Contains(msg, "ghcr.io/team, registry.example.com") {
			t.Errorf("message %q does not list the allowed registries", msg)
		}
	}
	if msg := ImageNotAllowed(&ExperimentSpec{Image: new("anything")}, nil); msg != "" {
		t.Errorf("with no prefixes every image is allowed, got %q", msg)
	}
}

func TestTrafficPercentOverLimit(t *testing.T) {
	SetMaxTrafficPercent(20)
	t.Cleanup(func() { SetMaxTrafficPercent(0) })
	if GetMaxTrafficPercent() != 20 {
		t.Fatalf("limit = %d, want 20", GetMaxTrafficPercent())
	}
	split := func(percent *int32) *ExperimentSpec {
		return &ExperimentSpec{Traffic: TrafficModeSplit, TrafficPercent: percent}
	}
	for _, tc := range []struct {
		name  string
		spec  *ExperimentSpec
		limit int32
		over  bool
	}{
		{"under", split(new(int32(20))), 20, false},
		{"over", split(new(int32(21))), 20, true},
		{"default under", split(nil), 20, false},
		{"default over", split(nil), DefaultTrafficPercent - 1, DefaultTrafficPercent > 1},
		{"no cap at 100", split(new(int32(100))), 100, false},
		{"no cap at 0", split(new(int32(100))), 0, false},
		{"not split", &ExperimentSpec{Traffic: TrafficModeNone, TrafficPercent: new(int32(90))}, 20, false},
	} {
		msg := TrafficPercentOverLimit(tc.spec, tc.limit)
		if (msg != "") != tc.over {
			t.Errorf("%s: TrafficPercentOverLimit = %q, want over %v", tc.name, msg, tc.over)
		}
	}
}
