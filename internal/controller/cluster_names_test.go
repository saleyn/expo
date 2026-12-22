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
	"strings"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestValidateClusterNames(t *testing.T) {
	t.Cleanup(func() { experimentalv1.SetValidClusterNames(nil) })

	exp := &experimentalv1.Experiment{Spec: experimentalv1.ExperimentSpec{TargetClusters: []string{testUnknownCluster}}}

	t.Run("no configured names accepts any name", func(t *testing.T) {
		experimentalv1.SetValidClusterNames(nil)
		if err := validateClusterNames(exp); err != nil {
			t.Errorf("unexpected error with no configured clusters: %v", err)
		}
	})

	t.Run("unknown name is rejected and the valid names are listed", func(t *testing.T) {
		experimentalv1.SetValidClusterNames([]string{"expo-e2e", "prod"})
		err := validateClusterNames(exp)
		if err == nil {
			t.Fatal("unknown cluster name should be rejected")
		}
		if !strings.Contains(err.Error(), testUnknownCluster) || !strings.Contains(err.Error(), "expo-e2e") {
			t.Errorf("error should name the bad cluster and the valid ones: %v", err)
		}
	})

	t.Run("known names pass", func(t *testing.T) {
		experimentalv1.SetValidClusterNames([]string{testUnknownCluster})
		if err := validateClusterNames(exp); err != nil {
			t.Errorf("known cluster rejected: %v", err)
		}
	})
}
