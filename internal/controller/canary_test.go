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

package controller

import (
	"maps"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// Header rule values used by the canary annotation tests.
const (
	testHeaderName  = "X-Experiment"
	testHeaderValue = "checkout-v2"
)

func TestCanaryAnnotations(t *testing.T) {
	base := map[string]string{
		annotationCanary:       "true",
		annotationCanaryWeight: "5",
	}
	withHeader := map[string]string{
		annotationCanaryByHeader:    testHeaderName,
		annotationCanaryHeaderValue: testHeaderValue,
	}
	withCookie := map[string]string{
		annotationCanaryByCookie: "exp-checkout",
	}
	cases := []struct {
		name  string
		match *experimentalv1.TrafficMatch
		extra map[string]string
	}{
		{name: "no match", match: nil},
		{name: "empty match", match: &experimentalv1.TrafficMatch{}},
		{
			name:  "header only",
			match: &experimentalv1.TrafficMatch{Header: &experimentalv1.HeaderMatch{Name: testHeaderName, Value: testHeaderValue}},
			extra: withHeader,
		},
		{
			name:  "cookie only",
			match: &experimentalv1.TrafficMatch{Cookie: new("exp-checkout")},
			extra: withCookie,
		},
		{
			name: "header and cookie",
			match: &experimentalv1.TrafficMatch{
				Header: &experimentalv1.HeaderMatch{Name: testHeaderName, Value: testHeaderValue},
				Cookie: new("exp-checkout"),
			},
			extra: map[string]string{
				annotationCanaryByHeader:    testHeaderName,
				annotationCanaryHeaderValue: testHeaderValue,
				annotationCanaryByCookie:    "exp-checkout",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := maps.Clone(base)
			maps.Copy(want, tc.extra)
			got := canaryAnnotations(tc.match, 5)
			if !maps.Equal(got, want) {
				t.Errorf("canaryAnnotations() = %v, want %v", got, want)
			}
		})
	}
}
