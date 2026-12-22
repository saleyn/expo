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

package v1

import (
	"slices"
	"testing"
)

func TestClusterNameRegistry(t *testing.T) {
	t.Cleanup(func() { SetValidClusterNames(nil) })

	SetValidClusterNames(nil)
	if !IsValidClusterName("anything") {
		t.Error("with no clusters configured, every name should be accepted")
	}
	if got := GetValidClusterNames(); len(got) != 0 {
		t.Errorf("GetValidClusterNames() = %v, want empty", got)
	}

	SetValidClusterNames([]string{testClusterStagingEU, "prod-us"})
	if !IsValidClusterName(testClusterStagingEU) || !IsValidClusterName("prod-us") {
		t.Error("configured clusters should be accepted")
	}
	if IsValidClusterName("unknown") {
		t.Error("unconfigured cluster should be rejected")
	}

	names := GetValidClusterNames()
	slices.Sort(names)
	if !slices.Equal(names, []string{"prod-us", testClusterStagingEU}) {
		t.Errorf("GetValidClusterNames() = %v", names)
	}

	// Setting the list replaces the previous one rather than merging.
	SetValidClusterNames([]string{"dev"})
	if IsValidClusterName(testClusterStagingEU) {
		t.Error("previous cluster should be removed when the list is replaced")
	}
}

func TestValidateBaselineSelector(t *testing.T) {
	tests := []struct {
		name     string
		selector map[string]string
		wantErr  bool
	}{
		{name: "empty selector is valid", selector: map[string]string{}, wantErr: false},
		{name: "nil selector is valid", selector: nil, wantErr: false},
		{name: "well-formed label", selector: map[string]string{"app": "my-app"}, wantErr: false},
		{name: "dotted and dashed key", selector: map[string]string{"app.kubernetes.io-name": "web_1"}, wantErr: false},
		{name: "empty key", selector: map[string]string{"": "v"}, wantErr: true},
		{name: "empty value", selector: map[string]string{"k": ""}, wantErr: true},
		{name: "key starting with dash", selector: map[string]string{"-bad": "v"}, wantErr: true},
		{name: "value with space", selector: map[string]string{"k": "has space"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateBaselineSelector(tt.selector)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateBaselineSelector(%v) error = %v, wantErr %v", tt.selector, err, tt.wantErr)
			}
		})
	}
}
