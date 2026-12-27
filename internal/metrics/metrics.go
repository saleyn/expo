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

// Package metrics defines the expo_ Prometheus metrics that the controller and
// the webhook code increment. It is a leaf package so both can import it. The
// metrics register on the controller-runtime registry, which the manager
// serves, so they need no endpoint or scrape configuration of their own.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Label values for the closed enumerations below.
const (
	// ReasonTTL, ReasonMerge and ReasonBranchDelete are the auto-disable reasons.
	ReasonTTL          = "ttl"
	ReasonMerge        = "merge"
	ReasonBranchDelete = "branch_delete"

	// Webhook results.
	ResultAccepted          = "accepted"
	ResultRejectedSignature = "rejected_signature"
	ResultRejectedParse     = "rejected_parse"
	ResultIgnored           = "ignored"
	ResultError             = "error"

	// Admission results and reasons. AdmissionReasonNone is the reason for an
	// allowed review, which has no failing check.
	AdmissionAllowed      = "allowed"
	AdmissionDenied       = "denied"
	AdmissionReasonNone   = "none"
	AdmissionReasonParse  = "unmarshal"
	AdmissionReasonName   = "name"
	AdmissionReasonMode   = "traffic_mode"
	AdmissionReasonPrereq = "traffic_prereq"
	AdmissionReasonField  = "unsupported_field"
	AdmissionReasonWork   = "workload_type"
	AdmissionReasonClust  = "cluster"
	AdmissionReasonPolicy = "policy"
	AdmissionReasonTTL    = "ttl"
)

var (
	// AutoDisables counts each automatic disable of an Experiment. It is
	// incremented at the disabling action, not on every reconcile.
	AutoDisables = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "expo_experiment_auto_disables_total",
		Help: "Experiments the controller disabled automatically, by reason and git provider.",
	}, []string{"reason", "provider"})

	// GitWebhookEvents counts each git webhook request by provider and result.
	GitWebhookEvents = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "expo_git_webhook_events_total",
		Help: "Git webhook requests received, by provider and result.",
	}, []string{"provider", "result"})

	// AdmissionReviews counts each Experiment admission review by result and
	// the first check that failed.
	AdmissionReviews = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "expo_admission_reviews_total",
		Help: "Experiment admission reviews, by result and the check that denied them.",
	}, []string{"result", "reason"})

	// TrafficBackendInfo is the traffic backend in effect. It is set once at
	// startup and is always 1.
	TrafficBackendInfo = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "expo_traffic_backend_info",
		Help: "Traffic backend in effect. Always 1; the backend label holds its name.",
	}, []string{"backend"})
)

func init() {
	ctrlmetrics.Registry.MustRegister(
		AutoDisables,
		GitWebhookEvents,
		AdmissionReviews,
		TrafficBackendInfo,
	)
}
