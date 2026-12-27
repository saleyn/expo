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
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestAdmissionRejectsWhatKubernetesRefusesLater checks names and selectors
// that the Experiment itself may carry but the objects made from it may not.
func TestAdmissionRejectsWhatKubernetesRefusesLater(t *testing.T) {
	const name, key, value = "experiment-dyn-checkout", "tier", "web"
	for _, tc := range []struct {
		what, name, key, value string
		op                     admissionv1.Operation
		deny                   string
	}{
		{"valid", name, "app.kubernetes.io/name", value, admissionv1.Create, ""},
		{"dotted name", "experiment-dyn-v1.2", key, value, admissionv1.Create, "metadata.name"},
		{"dotted name that exists", "experiment-dyn-v1.2", key, value, admissionv1.Update, ""},
		{"bad key", name, "-app", value, admissionv1.Create, "baselineSelector"},
		{"bad value", name, key, "a shop", admissionv1.Update, "baselineSelector"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			raw, err := json.Marshal(&experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: testNamespace},
				Spec: experimentalv1.ExperimentSpec{Branch: checkoutBranch,
					WorkloadType:     experimentalv1.WorkloadTypeDeployment,
					BaselineSelector: map[string]string{tc.key: tc.value}},
			})
			if err != nil {
				t.Fatal(err)
			}
			resp := NewAdmissionValidator(nil).ValidateExperiment(&admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{Operation: tc.op, Object: runtime.RawExtension{Raw: raw}}})
			if resp.Allowed != (tc.deny == "") || !strings.Contains(resp.Result.Message, tc.deny) {
				t.Errorf("allowed %v: %s; want denial for %q", resp.Allowed, resp.Result.Message, tc.deny)
			}
		})
	}
}
