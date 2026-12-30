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

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// TrafficMode defines how traffic is routed to experiment pods
// +kubebuilder:validation:Enum=none;split
type TrafficMode string

const (
	// TrafficModeNone: Experiment pods are isolated, no user traffic
	TrafficModeNone TrafficMode = "none"
	// TrafficModeSplit: Manual canary via weighted Ingress
	TrafficModeSplit TrafficMode = "split"
)

// SplitBy defines what trafficPercent is a share of
// +kubebuilder:validation:Enum=request;user
type SplitBy string

const (
	// SplitByRequest: a share of the requests, each sent to a side on its own
	SplitByRequest SplitBy = "request"
	// SplitByUser: a share of the users, who each stay on one side
	SplitByUser SplitBy = "user"
)

// Router names what sends a split experiment its traffic when that is not the
// traffic backend of the cluster
// +kubebuilder:validation:Enum=external
type Router string

// RouterExternal: a proxy that Expo does not configure reads the share from the
// experiment Service and routes by it
const RouterExternal Router = "external"

// DefaultTrafficPercent is the canary weight a split experiment gets when
// spec.trafficPercent is not set. It is deliberately small: an experiment that
// names no weight exposes as few users as possible until someone raises it.
const DefaultTrafficPercent int32 = 1

// WorkloadType defines the type of workload to create for the experiment
// +kubebuilder:validation:Enum=Deployment;StatefulSet
type WorkloadType string

const (
	WorkloadTypeDeployment  WorkloadType = "Deployment"
	WorkloadTypeStatefulSet WorkloadType = "StatefulSet"
)

// ExperimentPhase represents the current phase of an experiment
// +kubebuilder:validation:Enum=Pending;Running;Disabled;Failed
type ExperimentPhase string

const (
	PhasePending  ExperimentPhase = "Pending"
	PhaseRunning  ExperimentPhase = "Running"
	PhaseDisabled ExperimentPhase = "Disabled"
	PhaseFailed   ExperimentPhase = "Failed"
)

// Condition types for Experiment status
const (
	ConditionControllerActive = "ControllerActive"
	ConditionSpecValid        = "SpecValid"
	ConditionResourcesCreated = "ResourcesCreated"
	ConditionTrafficRouted    = "TrafficRouted"
	ConditionReady            = "Ready"
	// ConditionRestoreSkipped is True when the controller took the experiment
	// off a production route, and the route is not as it was before. It is
	// absent otherwise, and goes when the experiment starts again.
	ConditionRestoreSkipped = "RestoreSkipped"
)

// ExperimentSpec defines the desired state of Experiment
type ExperimentSpec struct {
	// Branch is the git branch name or image tag identifier
	// +kubebuilder:validation:MinLength=1
	Branch string `json:"branch"`

	// WorkloadType is the type of workload to create
	// +kubebuilder:validation:Required
	WorkloadType WorkloadType `json:"workloadType"`

	// Image is the container image URI. If omitted, derived from registry + branch
	// +optional
	Image *string `json:"image,omitempty"`

	// Replicas is the number of pod replicas
	// +kubebuilder:validation:Minimum=0
	// +optional
	// +kubebuilder:default=1
	Replicas *int32 `json:"replicas,omitempty"`

	// Traffic mode for routing user traffic
	// +optional
	// +kubebuilder:default=none
	Traffic TrafficMode `json:"traffic,omitempty"`

	// TrafficPercent is the percentage of traffic for split mode (0-100).
	// When unset, split mode uses DefaultTrafficPercent (1). Other modes
	// ignore it, so it has no API-server default: an unset field stays unset.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	TrafficPercent *int32 `json:"trafficPercent,omitempty"`

	// BaselineSelector selects production pods for template copying
	// +optional
	BaselineSelector map[string]string `json:"baselineSelector,omitempty"`

	// Config contains experiment-specific configuration as key-value pairs
	// +optional
	Config map[string]string `json:"config,omitempty"`

	// Enabled controls whether the experiment is active
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`

	// TTL is the time-to-live for the experiment (e.g., "7d", "48h")
	// +optional
	TTL *string `json:"ttl,omitempty"`

	// TargetClusters specifies which clusters run this experiment
	// +optional
	TargetClusters []string `json:"targetClusters,omitempty"`

	// Host is the hostname for split mode canary Ingress
	// +optional
	Host *string `json:"host,omitempty"`

	// GitWebhookSecret is the secret for validating git webhook signatures
	// +optional
	GitWebhookSecret *string `json:"gitWebhookSecret,omitempty"`

	// GitProvider is the git provider type (github, gitlab, gitea). When set,
	// the git webhook server applies only events that arrive from that
	// provider.
	// +optional
	GitProvider *string `json:"gitProvider,omitempty"`

	// Repository limits the git webhook server to events from this
	// repository, given as owner/name. A URL such as
	// https://github.com/owner/name works too. Unset, an event for the branch
	// from any repository applies.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Repository *string `json:"repository,omitempty"`

	// DisableOnMerge controls whether experiment auto-disables when branch is
	// merged
	// +optional
	DisableOnMerge *bool `json:"disableOnMerge,omitempty"`

	// Match routes requests to the experiment in split mode before the
	// trafficPercent weight applies. Requests that match neither rule still
	// follow trafficPercent. The rules are checked only at the edge route, the
	// canary Ingress or the production HTTPRoute for spec.host.
	// +optional
	Match *TrafficMatch `json:"match,omitempty"`

	// Router "external" says that a proxy which Expo does not configure divides
	// the traffic of spec.host, in split mode. Expo then writes no routing. It
	// publishes the host and the share on the experiment Service, for that
	// proxy to read. Unset means the traffic backend of the cluster.
	// +optional
	Router Router `json:"router,omitempty"`

	// SplitBy says what trafficPercent is a share of, in split mode under the
	// gateway backend. "request" sends each request to a side on its own.
	// "user" keeps a user on one side: the experiment gets every request of its
	// share of the users, by the bucket that the edge sets in the header
	// x-expo-bucket, and none of the others.
	// +kubebuilder:default=request
	// +optional
	SplitBy SplitBy `json:"splitBy,omitempty"`

	// SelectByHeader lets a request to spec.host choose this experiment by
	// name, with the header x-expo-experiment, in split mode under the gateway
	// backend. The value is the experiment's name, with or without the
	// experiment-dyn- prefix. Such requests are outside the traffic budget, and
	// anyone who can send the header reaches the experiment, so it is off by
	// default.
	// +optional
	SelectByHeader bool `json:"selectByHeader,omitempty"`

	// ExperimentGroup names the group whose experiments share one membership
	// tag under the gateway backend. Experiments in the same group route on the
	// same tag, so a request selected into the group at the edge reaches the
	// experiment variant of every service in it. It needs the manager flag
	// --group-edge-isolation, and HTTPRoutes for spec.host annotated
	// expo.aleynikov.org/tag-role: edge and internal. Unset keeps edge-only
	// weighting.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +optional
	ExperimentGroup *string `json:"experimentGroup,omitempty"`
}

// TrafficMatch holds the request properties that pin traffic to a split
// experiment. ingress-nginx checks the header rule first, then the cookie
// rule, then the weight.
type TrafficMatch struct {
	// Header routes requests whose header has exactly Value to the experiment
	// +optional
	Header *HeaderMatch `json:"header,omitempty"`

	// Cookie routes requests that carry this cookie with the value "always"
	// to the experiment. The cookie must be set by the client, the gateway,
	// or the application.
	// +optional
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_.-]+$`
	// +kubebuilder:validation:MaxLength=64
	Cookie *string `json:"cookie,omitempty"`
}

// HeaderMatch names a request header and the exact value that selects the
// experiment. The value is required: ingress-nginx treats a header without a
// value as "always" or "never", not as "any value".
type HeaderMatch struct {
	// Name is the HTTP header name, such as X-Experiment
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]+$`
	// +kubebuilder:validation:MaxLength=128
	Name string `json:"name"`

	// Value is the exact header value that routes to the experiment
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Value string `json:"value"`
}

// TrafficStatus records the traffic routing facts the controller observed
type TrafficStatus struct {
	// Backend is the traffic backend in effect for this experiment: nginx or
	// gateway, or external for a split with router: external
	// +optional
	Backend string `json:"backend,omitempty"`

	// Route is the production route that was examined. It is set only in split
	// mode under the gateway backend, when a route matches the host
	// +optional
	Route *RouteStatus `json:"route,omitempty"`
}

// RouteStatus identifies the production route of a split experiment
type RouteStatus struct {
	// Name is the name of the matched HTTPRoute
	Name string `json:"name"`

	// ParentRef is the parent Gateway that was examined, as namespace/name. It
	// is empty when the route names no parent
	// +optional
	ParentRef string `json:"parentRef,omitempty"`
}

// ExperimentStatus defines the observed state of Experiment
type ExperimentStatus struct {
	// Phase is the current lifecycle phase of the experiment
	// +optional
	Phase ExperimentPhase `json:"phase,omitempty"`

	// PodsReady is a human-readable pod readiness count (e.g., "2/2")
	// +optional
	PodsReady string `json:"podsReady,omitempty"`

	// TrafficServing is the actual traffic percentage being served
	// +optional
	TrafficServing string `json:"trafficServing,omitempty"`

	// Buckets lists the user buckets, 0 to 99, that an experiment with
	// splitBy: user owns on its host, in the order in which it took them.
	// +listType=atomic
	// +optional
	Buckets []int32 `json:"buckets,omitempty"`

	// Conditions represent the current state of the Experiment resource
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Traffic holds the observed traffic routing facts
	// +optional
	Traffic *TrafficStatus `json:"traffic,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed Experiment
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Message provides human-readable status message
	// +optional
	Message string `json:"message,omitempty"`

	// AutoDisabled is set when a merge or a deletion of the branch stopped
	// the experiment. spec.enabled is left as it was applied. The record is
	// removed when the experiment is restarted, disabled or moved to
	// another branch.
	// +optional
	AutoDisabled *AutoDisabled `json:"autoDisabled,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=exp

// Experiment is the Schema for the experiments API
type Experiment struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Experiment
	// +required
	Spec ExperimentSpec `json:"spec"`

	// status defines the observed state of Experiment
	// +optional
	Status ExperimentStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ExperimentList contains a list of Experiment
type ExperimentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Experiment `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Experiment{}, &ExperimentList{})
		return nil
	})
}
