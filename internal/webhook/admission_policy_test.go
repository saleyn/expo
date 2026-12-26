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

package webhook

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// TestAdmissionEnforcesClusterPolicy checks that admission refuses an image
// outside the allowed registries and a trafficPercent above the cap, and
// counts both under the policy reason.
func TestAdmissionEnforcesClusterPolicy(t *testing.T) {
	experimentalv1.SetAllowedImageRegistries([]string{"ghcr.io/team"})
	experimentalv1.SetMaxTrafficPercent(20)
	t.Cleanup(func() {
		experimentalv1.SetAllowedImageRegistries(nil)
		experimentalv1.SetMaxTrafficPercent(0)
	})
	exp := func(image string, percent int32) *experimentalv1.Experiment {
		return &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: "experiment-dyn-policy", Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:         testBranch,
				WorkloadType:   experimentalv1.WorkloadTypeDeployment,
				Traffic:        experimentalv1.TrafficModeSplit,
				Host:           new("checkout.example.com"),
				Image:          new(image),
				TrafficPercent: new(percent),
			},
		}
	}
	for _, tc := range []struct {
		name    string
		exp     *experimentalv1.Experiment
		allowed bool
		message string
	}{
		{"within policy", exp("ghcr.io/team/app:1", 20), true, ""},
		{"image outside the registries", exp("docker.io/evil/app:1", 20), false, "not under an allowed registry"},
		{"percent above the cap", exp("ghcr.io/team/app:1", 50), false, "above the cluster limit of 20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason := expometrics.AdmissionReasonPolicy
			result := expometrics.AdmissionDenied
			if tc.allowed {
				reason, result = expometrics.AdmissionReasonNone, expometrics.AdmissionAllowed
			}
			counter := expometrics.AdmissionReviews.WithLabelValues(result, reason)
			before := testutil.ToFloat64(counter)

			resp := NewAdmissionValidator(nil).ValidateExperiment(reviewOf(mustJSON(t, tc.exp)))
			if resp.Allowed != tc.allowed {
				t.Fatalf("allowed = %v, want %v: %s", resp.Allowed, tc.allowed, resp.Result.Message)
			}
			if !tc.allowed && !strings.Contains(resp.Result.Message, tc.message) {
				t.Errorf("message = %q, want it to contain %q", resp.Result.Message, tc.message)
			}
			if got := testutil.ToFloat64(counter); got != before+1 {
				t.Errorf("%s/%s count = %v, want %v", result, reason, got, before+1)
			}
		})
	}
}
