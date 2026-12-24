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
	"encoding/json"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// reviewOf wraps raw object bytes in an admission review.
func reviewOf(raw []byte) *admissionv1.AdmissionReview {
	return &admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			Name:      "review",
			Namespace: testNamespace,
			Object:    runtime.RawExtension{Raw: raw},
		},
	}
}

// TestAdmissionReviewCounts checks that each review adds one increment to the
// series of its result and of the first check that failed.
func TestAdmissionReviewCounts(t *testing.T) {
	validCluster := []string{"staging"}
	split := func(name string) *experimentalv1.Experiment {
		return &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				Traffic:      experimentalv1.TrafficModeSplit,
			},
		}
	}
	valid := split("experiment-dyn-ok")
	valid.Spec.Host = new("checkout.example.com")

	cases := []struct {
		name     string
		clusters []string
		raw      []byte
		result   string
		reason   string
	}{
		{
			name:   "allowed",
			raw:    mustJSON(t, valid),
			result: expometrics.AdmissionAllowed,
			reason: expometrics.AdmissionReasonNone,
		},
		{
			name:   "naming convention",
			raw:    mustJSON(t, split("checkout-v2")),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonName,
		},
		{
			name: "traffic mode",
			raw: mustJSON(t, func() *experimentalv1.Experiment {
				e := split("experiment-dyn-mode")
				e.Spec.Traffic = "sideways"
				return e
			}()),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonMode,
		},
		{
			name:   "split without host is a prerequisite",
			raw:    mustJSON(t, split("experiment-dyn-nohost")),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonPrereq,
		},
		{
			name: "workload type",
			raw: mustJSON(t, func() *experimentalv1.Experiment {
				e := valid.DeepCopy()
				e.Name = "experiment-dyn-workload"
				e.Spec.WorkloadType = "Job"
				return e
			}()),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonWork,
		},
		{
			name:     "cluster name",
			clusters: validCluster,
			raw: mustJSON(t, func() *experimentalv1.Experiment {
				e := valid.DeepCopy()
				e.Name = "experiment-dyn-cluster"
				e.Spec.TargetClusters = []string{"bogus"}
				return e
			}()),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonClust,
		},
		{
			name:   "unparsable object",
			raw:    []byte("{not json"),
			result: expometrics.AdmissionDenied,
			reason: expometrics.AdmissionReasonParse,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			av := NewAdmissionValidator(tc.clusters)
			counter := expometrics.AdmissionReviews.WithLabelValues(tc.result, tc.reason)
			before := testutil.ToFloat64(counter)

			av.ValidateExperiment(reviewOf(tc.raw))

			if got := testutil.ToFloat64(counter); got != before+1 {
				t.Fatalf("%s/%s count = %v, want %v", tc.result, tc.reason, got, before+1)
			}
		})
	}
}

// mustJSON encodes an object for an admission review.
func mustJSON(t *testing.T, obj any) []byte {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
