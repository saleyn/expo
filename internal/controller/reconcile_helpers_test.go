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

package controller

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestIsEnabled(t *testing.T) {
	cases := []struct {
		name    string
		enabled *bool
		want    bool
	}{
		{name: "unset counts as enabled", enabled: nil, want: true},
		{name: "true", enabled: new(true), want: true},
		{name: "false", enabled: new(false), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{Enabled: tc.enabled}}
			if got := isEnabled(exp); got != tc.want {
				t.Errorf("isEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestShouldDisableDueToTTL(t *testing.T) {
	created := metav1.NewTime(time.Now().Add(-2 * time.Hour))
	cases := []struct {
		name string
		ttl  *string
		want bool
	}{
		{name: "no TTL", ttl: nil, want: false},
		{name: "invalid TTL is ignored", ttl: new("7days"), want: false},
		{name: "TTL not reached", ttl: new("1d"), want: false},
		{name: "TTL reached", ttl: new("1h"), want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{CreationTimestamp: created},
				Spec:       experimentalv1.ExperimentSpec{TTL: tc.ttl},
			}
			if got := shouldDisableDueToTTL(exp); got != tc.want {
				t.Errorf("shouldDisableDueToTTL() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsTargetCluster(t *testing.T) {
	if !isTargetCluster(testProdCluster, []string{"stage", testProdCluster}) {
		t.Error("expected prod to be a target")
	}
	if isTargetCluster("dev", []string{"stage", "prod"}) {
		t.Error("expected dev not to be a target")
	}
}
