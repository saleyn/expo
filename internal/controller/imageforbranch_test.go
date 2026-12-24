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

import "testing"

func TestImageForBranch(t *testing.T) {
	cases := map[string]string{
		"main":                "ghcr.io/saleyn/experiment-k8s-controller:main",
		"feature/checkout-v2": "ghcr.io/saleyn/experiment-k8s-controller:feature-checkout-v2",
		"bugfix/auth/token":   "ghcr.io/saleyn/experiment-k8s-controller:bugfix-auth-token",
	}
	for branch, want := range cases {
		if got := imageForBranch(DefaultExperimentImageRepository, branch); got != want {
			t.Errorf("imageForBranch(%q) = %q, want %q", branch, got, want)
		}
	}
	if got := imageForBranch("registry.example.com/team/app", "feature/x"); got != "registry.example.com/team/app:feature-x" {
		t.Errorf("custom repository: got %q", got)
	}
}
