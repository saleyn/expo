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
	"fmt"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// Admission webhook validation functions support all git providers (GitHub,
// GitLab, Gitea, etc.) since they validate Experiment CRs at the Kubernetes API
// level, independent of git provider.

// AdmissionValidator validates Experiment resources at admission time
type AdmissionValidator struct {
	validClusterNames map[string]bool
}

// NewAdmissionValidator creates a new admission validator
func NewAdmissionValidator(clusterNames []string) *AdmissionValidator {
	clusters := make(map[string]bool)
	for _, name := range clusterNames {
		clusters[name] = true
	}
	return &AdmissionValidator{
		validClusterNames: clusters,
	}
}

// ValidateExperiment validates an Experiment resource. Each review adds one
// increment to expo_admission_reviews_total, labelled with the first check that
// failed.
func (av *AdmissionValidator) ValidateExperiment(ar *admissionv1.AdmissionReview) *admissionv1.AdmissionResponse {
	logger := log.Log.WithValues("operation", ar.Request.Operation, "name", ar.Request.Name, "namespace", ar.Request.Namespace)

	var exp experimentalv1.Experiment
	if err := json.Unmarshal(ar.Request.Object.Raw, &exp); err != nil {
		logger.Error(err, "Failed to unmarshal Experiment")
		countReview(expometrics.AdmissionDenied, expometrics.AdmissionReasonParse)
		return admissionResponse(false, fmt.Sprintf("Failed to unmarshal Experiment: %v", err))
	}

	logger = logger.WithValues("experimentName", exp.Name)

	if why := updateNeedsNoReview(ar.Request, &exp); why != "" {
		logger.V(1).Info("Allowed update without validation", "reason", why)
		countReview(expometrics.AdmissionAllowed, expometrics.AdmissionReasonNone)
		return admissionResponse(true, why)
	}

	// Collect all validation errors. reason is the check of the first error.
	var allErrors []string
	var reason string

	// 1. Validate naming convention
	if nameErrors := validateName(&exp, ar.Request.Operation); len(nameErrors) > 0 {
		allErrors = append(allErrors, nameErrors...)
		reason = firstReason(reason, expometrics.AdmissionReasonName)
	}

	// 2. Validate traffic mode
	if exp.Spec.Traffic != "" && exp.Spec.Traffic != experimentalv1.TrafficModeNone &&
		exp.Spec.Traffic != experimentalv1.TrafficModeSplit && exp.Spec.Traffic != experimentalv1.TrafficModeAll {
		allErrors = append(allErrors, fmt.Sprintf(
			"Invalid traffic mode '%s': must be 'none', 'split', or 'all'",
			exp.Spec.Traffic,
		))
		reason = firstReason(reason, expometrics.AdmissionReasonMode)
	}

	// 3. Validate traffic mode prerequisites. Split mode routes by host through a
	// canary Ingress; all mode joins the production pool chosen by baselineSelector.
	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit && (exp.Spec.Host == nil || *exp.Spec.Host == "") {
		allErrors = append(allErrors, fmt.Sprintf(
			"host field is required when traffic mode is '%s'",
			exp.Spec.Traffic,
		))
		reason = firstReason(reason, expometrics.AdmissionReasonPrereq)
	}
	if exp.Spec.Traffic == experimentalv1.TrafficModeAll && len(exp.Spec.BaselineSelector) == 0 {
		allErrors = append(allErrors, fmt.Sprintf(
			"baselineSelector is required when traffic mode is '%s'",
			exp.Spec.Traffic,
		))
		reason = firstReason(reason, expometrics.AdmissionReasonPrereq)
	}

	if err := experimentalv1.ValidateBaselineSelector(exp.Spec.BaselineSelector); err != nil {
		allErrors = append(allErrors, err.Error())
		reason = firstReason(reason, expometrics.AdmissionReasonField)
	}

	// Split fields that the manager's traffic backend cannot honor. The manager
	// always sets the backend; an unset one is the default, nginx.
	backend := experimentalv1.GetTrafficBackend()
	if backend == "" {
		backend = experimentalv1.TrafficBackendNginx
	}
	if fieldErrors := experimentalv1.UnsupportedSplitFields(&exp.Spec, backend); len(fieldErrors) > 0 {
		allErrors = append(allErrors, fieldErrors...)
		reason = firstReason(reason, expometrics.AdmissionReasonField)
	}

	// experimentGroup is trusted only behind an edge that strips inbound tags,
	// which the manager flag --group-edge-isolation declares.
	if backend == experimentalv1.TrafficBackendGateway {
		if msg := experimentalv1.GroupNeedsEdgeIsolation(&exp.Spec,
			experimentalv1.GetGroupEdgeIsolation()); msg != "" {
			allErrors = append(allErrors, msg)
			reason = firstReason(reason, expometrics.AdmissionReasonField)
		}
	}

	// The cluster's policy for experiments: where their images may come
	// from, and how much of a host's traffic one may take.
	if msg := experimentalv1.ImageNotAllowed(&exp.Spec,
		experimentalv1.GetAllowedImageRegistries()); msg != "" {
		allErrors = append(allErrors, msg)
		reason = firstReason(reason, expometrics.AdmissionReasonPolicy)
	}
	if msg := experimentalv1.TrafficPercentOverLimit(&exp.Spec,
		experimentalv1.GetMaxTrafficPercent()); msg != "" {
		allErrors = append(allErrors, msg)
		reason = firstReason(reason, expometrics.AdmissionReasonPolicy)
	}

	if msg := experimentalv1.TTLInvalid(&exp.Spec); msg != "" {
		allErrors = append(allErrors, msg)
		reason = firstReason(reason, expometrics.AdmissionReasonTTL)
	}

	// 4. Validate workload type
	if exp.Spec.WorkloadType != experimentalv1.WorkloadTypeDeployment &&
		exp.Spec.WorkloadType != experimentalv1.WorkloadTypeStatefulSet {
		allErrors = append(allErrors, fmt.Sprintf(
			"Invalid workloadType '%s': must be 'Deployment' or 'StatefulSet'",
			exp.Spec.WorkloadType,
		))
		reason = firstReason(reason, expometrics.AdmissionReasonWork)
	}

	// 5. Validate cluster targeting (if clusters are configured)
	if len(av.validClusterNames) > 0 {
		for _, cluster := range exp.Spec.TargetClusters {
			if !av.validClusterNames[cluster] {
				validClusters := make([]string, 0, len(av.validClusterNames))
				for name := range av.validClusterNames {
					validClusters = append(validClusters, name)
				}
				allErrors = append(allErrors, fmt.Sprintf(
					"Invalid cluster name '%s'. Valid clusters: %s",
					cluster,
					strings.Join(validClusters, ", "),
				))
				reason = firstReason(reason, expometrics.AdmissionReasonClust)
			}
		}
	}

	if len(allErrors) > 0 {
		errorMsg := strings.Join(allErrors, "; ")
		logger.Info("Validation failed", "errors", errorMsg)
		countReview(expometrics.AdmissionDenied, reason)
		return admissionResponse(false, errorMsg)
	}

	logger.Info("Validation passed")
	countReview(expometrics.AdmissionAllowed, expometrics.AdmissionReasonNone)
	return admissionResponse(true, "Validation passed")
}

// validateName returns what is wrong with the experiment's name. A name cannot
// change, so its length and characters are checked only when it is chosen.
func validateName(exp *experimentalv1.Experiment, op admissionv1.Operation) []string {
	var msgs []string
	if !strings.HasPrefix(exp.Name, "experiment-dyn-") {
		msgs = append(msgs, fmt.Sprintf(
			"Experiment name must follow convention: experiment-dyn-* (e.g., experiment-dyn-checkout-v2), got: %s",
			exp.Name,
		))
	}
	if op == admissionv1.Create {
		for _, msg := range []string{
			experimentalv1.NameTooLong(exp.Name, exp.Spec.WorkloadType),
			experimentalv1.NameInvalid(exp.Name),
		} {
			if msg != "" {
				msgs = append(msgs, msg)
			}
		}
	}
	return msgs
}

// updateNeedsNoReview returns why an update is allowed without validation, or
// "" when it must be validated. The rules come from manager flags, which can
// tighten after an experiment is stored, so a stored experiment may no longer
// pass them. Rejecting every update of such an experiment would stop the
// controller from removing its finalizer, and stop anyone from disabling it.
// So an update passes when the experiment is being deleted, when its spec is
// unchanged, as with a finalizer or label change, or when the only change
// disables it. The controller reports a stored experiment that breaks the
// rules as Failed and takes it out of traffic.
func updateNeedsNoReview(req *admissionv1.AdmissionRequest, exp *experimentalv1.Experiment) string {
	if req.Operation != admissionv1.Update || len(req.OldObject.Raw) == 0 {
		return ""
	}
	var old experimentalv1.Experiment
	if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil {
		return ""
	}
	switch {
	case exp.DeletionTimestamp != nil:
		return "Experiment is being deleted"
	case equality.Semantic.DeepEqual(old.Spec, exp.Spec):
		return "Spec is unchanged"
	case disablesOnly(&old.Spec, &exp.Spec):
		return "Update only disables the experiment"
	}
	return ""
}

// disablesOnly reports whether after is before with enabled set to false.
func disablesOnly(before, after *experimentalv1.ExperimentSpec) bool {
	if after.Enabled == nil || *after.Enabled {
		return false
	}
	disabled := before.DeepCopy()
	disabled.Enabled = after.Enabled
	return equality.Semantic.DeepEqual(disabled, after)
}

// firstReason keeps the reason of the first failing check and takes next only
// when no check has failed yet.
func firstReason(current, next string) string {
	if current != "" {
		return current
	}
	return next
}

// countReview counts one admission review by result and reason.
func countReview(result, reason string) {
	expometrics.AdmissionReviews.WithLabelValues(result, reason).Inc()
}

// admissionResponse creates an admission response
func admissionResponse(allowed bool, message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		Allowed: allowed,
		Result: &metav1.Status{
			Message: message,
		},
	}
}
