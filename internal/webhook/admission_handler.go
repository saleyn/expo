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

// Package webhook validates Experiment resources and serves the admission handler.
//
// The marker below makes make manifests generate config/webhook/manifests.yaml.
//
// +kubebuilder:webhook:path=/validate-experiment,mutating=false,failurePolicy=fail,sideEffects=None,groups=expo.aleynikov.org,resources=experiments,verbs=create;update,versions=v1,name=experiments.expo.aleynikov.org,admissionReviewVersions=v1
package webhook

import (
	"context"

	admissionv1 "k8s.io/api/admission/v1"
	ctrladmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// ExperimentAdmissionHandler serves AdmissionValidator on the manager's webhook server,
// so the Kubernetes API server rejects an invalid Experiment before it is stored.
// The validation rules are the same ones `expo lint` runs.
type ExperimentAdmissionHandler struct {
	Validator *AdmissionValidator
}

// Handle validates the object of a create or update. A delete carries no object,
// so it is always allowed.
func (h *ExperimentAdmissionHandler) Handle(_ context.Context, req ctrladmission.Request) ctrladmission.Response {
	if req.Operation == admissionv1.Delete {
		return ctrladmission.Allowed("")
	}
	resp := h.Validator.ValidateExperiment(&admissionv1.AdmissionReview{Request: &req.AdmissionRequest})
	if resp.Allowed {
		return ctrladmission.Allowed(resp.Result.Message)
	}
	return ctrladmission.Denied(resp.Result.Message)
}
