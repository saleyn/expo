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
	"context"
	"encoding/json"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrladmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const handlerExperimentName = "experiment-dyn-checkout-v2"

func handlerRequest(t *testing.T, op admissionv1.Operation, exp *experimentalv1.Experiment) ctrladmission.Request {
	t.Helper()
	req := ctrladmission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: op,
		Name:      exp.Name,
		Namespace: testNamespace,
	}}
	if exp != nil {
		raw, err := json.Marshal(exp)
		if err != nil {
			t.Fatal(err)
		}
		req.Object = runtime.RawExtension{Raw: raw}
	}
	return req
}

func validSplitExperiment() *experimentalv1.Experiment {
	host := "checkout.example.com"
	return &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: handlerExperimentName, Namespace: testNamespace},
		Spec: experimentalv1.ExperimentSpec{
			Branch:         "main",
			WorkloadType:   experimentalv1.WorkloadTypeDeployment,
			Traffic:        experimentalv1.TrafficModeSplit,
			TrafficPercent: new(int32(10)),
			Host:           &host,
		},
	}
}

func TestExperimentAdmissionHandler(t *testing.T) {
	h := &ExperimentAdmissionHandler{Validator: NewAdmissionValidator(nil)}

	t.Run("allows a valid split experiment", func(t *testing.T) {
		resp := h.Handle(context.Background(), handlerRequest(t, admissionv1.Create, validSplitExperiment()))
		if !resp.Allowed {
			t.Fatalf("expected allowed, got %+v", resp.Result)
		}
	})

	t.Run("denies a name outside the convention with the validator's message", func(t *testing.T) {
		exp := validSplitExperiment()
		exp.Name = "checkout"
		resp := h.Handle(context.Background(), handlerRequest(t, admissionv1.Update, exp))
		if resp.Allowed {
			t.Fatal("expected denied")
		}
		if !strings.Contains(resp.Result.Message, "experiment-dyn-") {
			t.Fatalf("message does not name the convention: %q", resp.Result.Message)
		}
	})

	t.Run("denies a split experiment without a host", func(t *testing.T) {
		exp := validSplitExperiment()
		exp.Spec.Host = nil
		resp := h.Handle(context.Background(), handlerRequest(t, admissionv1.Create, exp))
		if resp.Allowed || !strings.Contains(resp.Result.Message, "host field is required") {
			t.Fatalf("expected host refusal, got allowed=%v message=%q", resp.Allowed, resp.Result.Message)
		}
	})

	t.Run("allows a delete without an object", func(t *testing.T) {
		req := ctrladmission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Delete,
			Name:      handlerExperimentName,
			Namespace: testNamespace,
		}}
		if resp := h.Handle(context.Background(), req); !resp.Allowed {
			t.Fatalf("expected a delete to be allowed, got %+v", resp.Result)
		}
	})

	t.Run("denies an object that does not unmarshal", func(t *testing.T) {
		req := ctrladmission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			Name:      "experiment-dyn-x",
			Namespace: testNamespace,
			Object:    runtime.RawExtension{Raw: []byte("{")},
		}}
		if resp := h.Handle(context.Background(), req); resp.Allowed {
			t.Fatal("expected denied for malformed JSON")
		}
	})
}
