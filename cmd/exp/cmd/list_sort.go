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
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// sortColumns are the columns expo list can sort by, named as in the table headers.
// columnTTL is the sort column for spec.ttl.
const columnTTL = "ttl"

var sortColumns = []string{keyName, "phase", "enabled", "traffic", "pods", columnTTL, "expires", "age"}

type sortKey struct {
	column string
	desc   bool
}

// parseSortSpec parses a comma-separated list such as "name,phase:desc". Each column
// may be followed by :asc (the default) or :desc. An empty spec means no sort keys.
func parseSortSpec(spec string) ([]sortKey, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var keys []sortKey
	seen := map[string]bool{}
	for part := range strings.SplitSeq(spec, ",") {
		name, dir, _ := strings.Cut(strings.TrimSpace(part), ":")
		name = strings.ToLower(strings.TrimSpace(name))
		if !slices.Contains(sortColumns, name) {
			return nil, fmt.Errorf("unknown sort column %q (use %s)", name, strings.Join(sortColumns, ", "))
		}
		if seen[name] {
			return nil, fmt.Errorf("sort column %q is given more than once", name)
		}
		seen[name] = true

		key := sortKey{column: name}
		switch strings.ToLower(strings.TrimSpace(dir)) {
		case "", "asc":
		case "desc":
			key.desc = true
		default:
			return nil, fmt.Errorf("sort direction for %q must be asc or desc, got %q", name, dir)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// sortItems orders items by the keys in turn. An experiment missing a value (for
// example one without a TTL) sorts last, whatever the direction. Name, ascending,
// breaks any remaining tie.
func sortItems(items []experimentalv1.Experiment, keys []sortKey, now time.Time) {
	slices.SortStableFunc(items, func(a, b experimentalv1.Experiment) int {
		for _, k := range keys {
			c, missA, missB := compareColumn(k.column, &a, &b, now)
			switch {
			case missA && missB:
				continue
			case missA:
				return 1
			case missB:
				return -1
			case c == 0:
				continue
			case k.desc:
				return -c
			default:
				return c
			}
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// compareColumn compares two experiments on one column. missA or missB is set when
// that experiment has no value for the column.
func compareColumn(column string, a, b *experimentalv1.Experiment, now time.Time) (c int, missA, missB bool) {
	switch column {
	case "name":
		return strings.Compare(a.Name, b.Name), false, false
	case "phase":
		return strings.Compare(string(a.Status.Phase), string(b.Status.Phase)), false, false
	case "enabled":
		return cmpBool(isEnabled(a), isEnabled(b)), false, false
	case "traffic":
		return strings.Compare(trafficDescription(a), trafficDescription(b)), false, false
	case "pods":
		readyA, totalA, okA := parsePods(a.Status.PodsReady)
		readyB, totalB, okB := parsePods(b.Status.PodsReady)
		if !okA || !okB {
			return 0, !okA, !okB
		}
		if c := cmp.Compare(readyA, readyB); c != 0 {
			return c, false, false
		}
		return cmp.Compare(totalA, totalB), false, false
	case columnTTL:
		ttlA, okA := ttlDuration(a)
		ttlB, okB := ttlDuration(b)
		if !okA || !okB {
			return 0, !okA, !okB
		}
		return cmp.Compare(ttlA, ttlB), false, false
	case "expires":
		expA, okA := expiresAt(a)
		expB, okB := expiresAt(b)
		if !okA || !okB {
			return 0, !okA, !okB
		}
		return expA.Compare(expB), false, false
	case "age":
		return cmp.Compare(now.Sub(a.CreationTimestamp.Time), now.Sub(b.CreationTimestamp.Time)), false, false
	}
	return 0, false, false
}

// cmpBool orders false before true.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// parsePods reads the "ready/total" form of PodsReady.
func parsePods(s string) (ready, total int, ok bool) {
	r, t, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, false
	}
	ready, errR := strconv.Atoi(r)
	total, errT := strconv.Atoi(t)
	return ready, total, errR == nil && errT == nil
}

// ttlDuration returns the experiment's TTL as a duration, when it has a valid one.
func ttlDuration(exp *experimentalv1.Experiment) (time.Duration, bool) {
	if exp.Spec.TTL == nil {
		return 0, false
	}
	d, err := experimentalv1.ParseTTL(*exp.Spec.TTL)
	return d, err == nil
}

// expiresAt returns when the experiment's TTL ends: creation time plus TTL.
func expiresAt(exp *experimentalv1.Experiment) (time.Time, bool) {
	d, ok := ttlDuration(exp)
	if !ok {
		return time.Time{}, false
	}
	return exp.CreationTimestamp.Add(d), true
}
