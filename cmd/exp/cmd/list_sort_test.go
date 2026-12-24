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

package cmd

import (
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestParseSortSpec(t *testing.T) {
	keys, err := parseSortSpec("name,phase:desc")
	if err != nil {
		t.Fatalf("parseSortSpec: %v", err)
	}
	want := []sortKey{{column: "name"}, {column: "phase", desc: true}}
	if len(keys) != len(want) || keys[0] != want[0] || keys[1] != want[1] {
		t.Errorf("keys = %+v, want %+v", keys, want)
	}

	if keys, err := parseSortSpec("  "); err != nil || keys != nil {
		t.Errorf("empty spec = %+v, %v; want no keys", keys, err)
	}
	if keys, err := parseSortSpec("TTL:ASC"); err != nil || keys[0] != (sortKey{column: columnTTL}) {
		t.Errorf("case and :asc = %+v, %v", keys, err)
	}

	for _, bad := range []string{"colour", "name:up", "name,name", "name,,phase"} {
		if _, err := parseSortSpec(bad); err == nil {
			t.Errorf("parseSortSpec(%q) should fail", bad)
		}
	}
	if _, err := parseSortSpec("colour"); err == nil || !strings.Contains(err.Error(), "use name") {
		t.Errorf("unknown column error should list the valid columns, got %v", err)
	}
}

// sortFixture returns experiments created at fixed times, so their ages and expiry
// times are known.
func sortFixture(now time.Time) []experimentalv1.Experiment {
	mk := func(name, phase, pods, ttl string, ageHours int) experimentalv1.Experiment {
		e := experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				CreationTimestamp: metav1.NewTime(now.Add(-time.Duration(ageHours) * time.Hour)),
			},
			Status: experimentalv1.ExperimentStatus{Phase: experimentalv1.ExperimentPhase(phase), PodsReady: pods},
		}
		if ttl != "" {
			e.Spec.TTL = &ttl
		}
		return e
	}
	return []experimentalv1.Experiment{
		mk("beta", "Running", "10/10", "2h", 5),
		mk("alpha", "Failed", "2/2", "", 1),
		mk("gamma", "Running", "2/10", "1d", 3),
		mk("delta", "Pending", "", "30m", 2),
	}
}

func names(items []experimentalv1.Experiment) string {
	out := make([]string, 0, len(items))
	for _, e := range items {
		out = append(out, e.Name)
	}
	return strings.Join(out, " ")
}

func TestSortItems(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		spec string
		want string
	}{
		{"", "alpha beta delta gamma"},                // default: name
		{"name:desc", "gamma delta beta alpha"},       // reversed
		{"phase", "alpha delta beta gamma"},           // Failed, Pending, Running; ties by name
		{"phase:desc,name", "beta gamma delta alpha"}, // Running, Pending, Failed
		{"pods", "alpha gamma beta delta"},            // 2/2 < 2/10 < 10/10 numerically; missing last
		{"pods:desc", "beta gamma alpha delta"},
		{columnTTL, "delta beta gamma alpha"},          // 30m, 2h, 1d; no TTL last
		{"ttl:desc", "gamma beta delta alpha"},         // reversed, still no TTL last
		{"age", "alpha delta gamma beta"},              // youngest first: 1h, 2h, 3h, 5h
		{"age:desc", "beta gamma delta alpha"},         // oldest first
		{"enabled:desc,age", "alpha delta gamma beta"}, // all enabled, so age decides
	}
	for _, tt := range tests {
		t.Run(tt.spec, func(t *testing.T) {
			keys, err := parseSortSpec(tt.spec)
			if err != nil {
				t.Fatalf("parseSortSpec: %v", err)
			}
			items := sortFixture(now)
			sortItems(items, keys, now)
			if got := names(items); got != tt.want {
				t.Errorf("sorted = %q, want %q", got, tt.want)
			}
		})
	}
}
