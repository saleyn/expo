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

package utils

import (
	"io"
	"strings"
	"testing"
)

func TestStringReaderReturnsTheString(t *testing.T) {
	data, err := io.ReadAll(StringReader("apiVersion: v1"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "apiVersion: v1" {
		t.Errorf("StringReader returned %q", data)
	}
}

func TestDualModeYAMLHelpers(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want []string
	}{
		{
			name: "synced mode Deployment",
			yaml: ExpSyncedModeYAML("app", "feature/x"),
			want: []string{"kind: Deployment", "name: experiment-syn-app", "experiment-name: app"},
		},
		{
			name: "dynamic mode Experiment",
			yaml: ExpDynamicModeYAML("app", "feature/x"),
			want: []string{"kind: Experiment", "name: experiment-dyn-app", "branch: feature/x", "traffic: none"},
		},
		{
			name: "dynamic mode with split traffic",
			yaml: ExpDynamicModeWithTrafficYAML("app", "feature/x", 25),
			want: []string{"traffic: split", "trafficPercent: 25", "host: api.example.com"},
		},
		{
			name: "both modes",
			yaml: ExpBothModesYAML("app", "feature/x"),
			want: []string{"experiment-syn-app-syn", "kind: Experiment", "branch: feature/x"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range tc.want {
				if !strings.Contains(tc.yaml, s) {
					t.Errorf("YAML is missing %q:\n%s", s, tc.yaml)
				}
			}
		})
	}
}
