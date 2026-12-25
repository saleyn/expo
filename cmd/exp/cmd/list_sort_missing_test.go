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
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestSortItemsMissingValues sorts by columns that some experiments have no
// value for. Those go last in both directions, ordered by name.
func TestSortItemsMissingValues(t *testing.T) {
	const soon, late, noTTLAll, noTTLNone = "b-soon", "a-late", "c-no-ttl", "d-no-ttl"
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	item := func(name, ttl string, age time.Duration, traffic experimentalv1.TrafficMode) experimentalv1.Experiment {
		e := experimentalv1.Experiment{ObjectMeta: metav1.ObjectMeta{
			Name: name, CreationTimestamp: metav1.NewTime(now.Add(-age)),
		}}
		e.Spec.Traffic = traffic
		if ttl != "" {
			e.Spec.TTL = &ttl
		}
		return e
	}
	items := []experimentalv1.Experiment{
		item(noTTLNone, "", time.Hour, experimentalv1.TrafficModeNone),
		item(late, "48h", time.Hour, experimentalv1.TrafficModeNone),
		item(noTTLAll, "", time.Hour, experimentalv1.TrafficModeAll),
		item(soon, "24h", 20*time.Hour, experimentalv1.TrafficModeNone),
	}
	for _, tc := range []struct {
		key  sortKey
		want []string
	}{
		{sortKey{column: "expires"}, []string{soon, late, noTTLAll, noTTLNone}},
		{sortKey{column: "expires", desc: true}, []string{late, soon, noTTLAll, noTTLNone}},
		{sortKey{column: "traffic"}, []string{noTTLAll, late, soon, noTTLNone}},
	} {
		got := slices.Clone(items)
		sortItems(got, []sortKey{tc.key}, now)
		names := make([]string, 0, len(got))
		for _, e := range got {
			names = append(names, e.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("sort by %+v = %v, want %v", tc.key, names, tc.want)
		}
	}
}
