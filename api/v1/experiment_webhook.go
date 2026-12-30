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
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Validation functions for Experiment resources
// These functions can be called from the controller, CLI tools, and admission webhooks

// validClusterNames holds the list of known cluster names (can be populated from config)
var validClusterNames = make(map[string]bool)

// SetValidClusterNames sets the list of valid cluster names for validation
func SetValidClusterNames(clusters []string) {
	validClusterNames = make(map[string]bool)
	for _, cluster := range clusters {
		validClusterNames[cluster] = true
	}
}

// IsValidClusterName checks if a cluster name is in the valid list
func IsValidClusterName(cluster string) bool {
	if len(validClusterNames) == 0 {
		return true // Skip validation if no clusters are configured
	}
	return validClusterNames[cluster]
}

// GetValidClusterNames returns the list of valid cluster names
func GetValidClusterNames() []string {
	names := make([]string, 0, len(validClusterNames))
	for name := range validClusterNames {
		names = append(names, name)
	}
	return names
}

// ValidateBaselineSelector checks that a selector holds labels that a pod can
// carry. Keys may have a prefix, as in app.kubernetes.io/name. An empty value
// is valid for Kubernetes but rejected here, since a selector with one is
// almost always a value that was left out.
func ValidateBaselineSelector(selector map[string]string) *field.Error {
	path := field.NewPath("spec").Child("baselineSelector")
	for _, key := range slices.Sorted(maps.Keys(selector)) {
		value := selector[key]
		if msgs := validation.IsQualifiedName(key); len(msgs) > 0 {
			return field.Invalid(path.Key(key), key, strings.Join(msgs, "; "))
		}
		if value == "" {
			return field.Invalid(path.Key(key), value, "the value must not be empty")
		}
		if msgs := validation.IsValidLabelValue(value); len(msgs) > 0 {
			return field.Invalid(path.Key(key), value, strings.Join(msgs, "; "))
		}
	}
	return nil
}

// Traffic backend names, as the manager's --traffic-backend flag resolves them.
// They are repeated here so this package does not import the controller.
const (
	TrafficBackendNginx   = "nginx"
	TrafficBackendGateway = "gateway"
)

// trafficBackend is the backend the manager resolved at startup. Empty means
// unknown, as in expo lint without --traffic-backend.
var trafficBackend string

// SetTrafficBackend records the manager's resolved traffic backend for
// admission checks.
func SetTrafficBackend(backend string) { trafficBackend = backend }

// GetTrafficBackend returns the backend set by SetTrafficBackend.
func GetTrafficBackend() string { return trafficBackend }

// groupEdgeIsolation is the manager's --group-edge-isolation setting.
var groupEdgeIsolation bool

// SetGroupEdgeIsolation records whether the manager runs with
// --group-edge-isolation, for admission checks.
func SetGroupEdgeIsolation(enabled bool) { groupEdgeIsolation = enabled }

// GetGroupEdgeIsolation returns the setting recorded by SetGroupEdgeIsolation.
func GetGroupEdgeIsolation() bool { return groupEdgeIsolation }

// GroupNeedsEdgeIsolation returns a message when a split spec sets
// experimentGroup and enabled is false, and "" otherwise. Without the flag no
// edge strips an inbound tag, so a client could place itself in the group.
func GroupNeedsEdgeIsolation(spec *ExperimentSpec, enabled bool) string {
	if enabled || spec.Traffic != TrafficModeSplit ||
		spec.ExperimentGroup == nil || *spec.ExperimentGroup == "" {
		return ""
	}
	return "spec.experimentGroup needs the manager flag --group-edge-isolation, " +
		"which makes the edge strip inbound tags"
}

// BackendSpecificField is a split-mode field that only some traffic backends
// honor. Accepting it under another backend would make the same experiment file
// behave differently, so admission rejects it there and lint reports it.
// It holds a function, so it is not an API object and gets no deepcopy code.
// +kubebuilder:object:generate=false
type BackendSpecificField struct {
	// Path is the field path shown in messages, such as spec.match.percent.
	Path string
	// Backends lists the backends that honor the field.
	Backends []string
	// IsSet reports whether spec sets the field.
	IsSet func(spec *ExperimentSpec) bool
}

// DynamicNamePrefix starts the name of every Experiment that admission accepts.
const DynamicNamePrefix = "experiment-dyn-"

// SelectProduction is the value of the x-expo-experiment header that chooses
// production, so no experiment can be chosen by it.
const SelectProduction = "production"

// SelectionNames returns the values of the x-expo-experiment header that choose
// the experiment called name: the name, and the name without its prefix.
func SelectionNames(name string) []string {
	if short, ok := strings.CutPrefix(name, DynamicNamePrefix); ok && short != "" {
		return []string{name, short}
	}
	return []string{name}
}

// SelectionNameReserved returns a message when exp sets selectByHeader and would
// be chosen by the value that means production, and "" otherwise.
func SelectionNameReserved(exp *Experiment) string {
	if !exp.Spec.SelectByHeader || exp.Spec.Traffic != TrafficModeSplit ||
		!slices.Contains(SelectionNames(exp.Name), SelectProduction) {
		return ""
	}
	return fmt.Sprintf("spec.selectByHeader cannot be set on %s: the name %q chooses production", exp.Name, SelectProduction)
}

// SplitsByUser reports whether spec asks for a sticky split, whose
// trafficPercent is a share of the users.
func SplitsByUser(spec *ExperimentSpec) bool {
	return spec.Traffic == TrafficModeSplit && spec.SplitBy == SplitByUser
}

// RoutedExternally reports whether spec leaves the routing of its split to a
// proxy that Expo does not configure.
func RoutedExternally(spec *ExperimentSpec) bool {
	return spec.Traffic == TrafficModeSplit && spec.Router == RouterExternal
}

// BackendSpecificFields lists the split-mode fields that not every backend
// honors. An external router honors none of them, since it chooses the side of
// a request itself. experimentGroup is honored only by gateway, where it shares
// a membership tag across services; nginx cannot route on that tag. Nor can it
// choose one of several experiments by a header, or give one a set of buckets.
var BackendSpecificFields = []BackendSpecificField{
	{
		Path:     "spec.match",
		Backends: []string{TrafficBackendNginx, TrafficBackendGateway},
		IsSet:    func(spec *ExperimentSpec) bool { return spec.Match != nil },
	},
	{
		Path:     "spec.experimentGroup",
		Backends: []string{TrafficBackendGateway},
		IsSet: func(spec *ExperimentSpec) bool {
			return spec.ExperimentGroup != nil && *spec.ExperimentGroup != ""
		},
	},
	{
		Path:     "spec.selectByHeader",
		Backends: []string{TrafficBackendGateway},
		IsSet:    func(spec *ExperimentSpec) bool { return spec.SelectByHeader },
	},
	{
		Path:     "spec.splitBy: user",
		Backends: []string{TrafficBackendGateway},
		IsSet:    func(spec *ExperimentSpec) bool { return spec.SplitBy == SplitByUser },
	},
}

// UnsupportedSplitFields returns one message per backend-specific field that a
// split experiment sets and backend does not honor. With an empty backend, a
// field is reported unless every backend honors it, since the cluster that will
// run the file is unknown. An experiment with an external router is checked for
// that router, whatever the backend.
func UnsupportedSplitFields(spec *ExperimentSpec, backend string) []string {
	if spec.Traffic != TrafficModeSplit {
		return nil
	}
	var messages []string
	for _, f := range BackendSpecificFields {
		if !f.IsSet(spec) {
			continue
		}
		supported := strings.Join(f.Backends, ", ")
		switch {
		case RoutedExternally(spec):
			messages = append(messages, fmt.Sprintf(
				"%s cannot be set with router: external, since the external router makes this choice", f.Path))
		case backend == "" && slices.Contains(f.Backends, TrafficBackendNginx) &&
			slices.Contains(f.Backends, TrafficBackendGateway):
			// Every backend that a cluster can have honors the field.
		case backend == "":
			messages = append(messages, fmt.Sprintf(
				"%s is honored only by the %s traffic backend", f.Path, supported))
		case !slices.Contains(f.Backends, backend):
			messages = append(messages, fmt.Sprintf(
				"%s is not supported by the %s traffic backend (supported by: %s)", f.Path, backend, supported))
		}
	}
	return messages
}

// allowedImageRegistries is the manager's --allowed-image-registries setting.
// Empty allows every image.
var allowedImageRegistries []string

// SetAllowedImageRegistries records the registries or repository prefixes
// that spec.image may name, for the reconciler and admission checks. Empty
// entries are dropped, and a trailing "/" is removed.
func SetAllowedImageRegistries(prefixes []string) {
	allowedImageRegistries = nil
	for _, p := range prefixes {
		if p = strings.TrimSuffix(strings.TrimSpace(p), "/"); p != "" {
			allowedImageRegistries = append(allowedImageRegistries, p)
		}
	}
}

// GetAllowedImageRegistries returns the prefixes set by
// SetAllowedImageRegistries.
func GetAllowedImageRegistries() []string { return allowedImageRegistries }

// ImageNotAllowed returns a message when spec.image is set and is under none
// of the allowed prefixes, and "" otherwise. An image is under a prefix when
// it starts with the prefix and a "/", so ghcr.io/team does not allow
// ghcr.io/teamx/app. Without prefixes every image is allowed. An experiment
// without spec.image runs the operator's repository or the baseline's own
// image, so it is not checked.
func ImageNotAllowed(spec *ExperimentSpec, prefixes []string) string {
	if len(prefixes) == 0 || spec.Image == nil {
		return ""
	}
	image := *spec.Image
	for _, p := range prefixes {
		if strings.HasPrefix(image, p+"/") {
			return ""
		}
	}
	return fmt.Sprintf("spec.image %q is not under an allowed registry (%s)",
		image, strings.Join(prefixes, ", "))
}

// maxTrafficPercent is the manager's --max-traffic-percent setting. Zero
// means no cap below 100.
var maxTrafficPercent int32

// SetMaxTrafficPercent records the largest trafficPercent a split experiment
// may request, for the reconciler and admission checks.
func SetMaxTrafficPercent(limit int32) { maxTrafficPercent = limit }

// GetMaxTrafficPercent returns the cap set by SetMaxTrafficPercent.
func GetMaxTrafficPercent() int32 { return maxTrafficPercent }

// TrafficPercentOverLimit returns a message when a split spec asks for more
// than limit percent of the host's traffic, counting the default when
// trafficPercent is unset, and "" otherwise. A limit of 0 or 100 or more is
// no cap. Requests that match spec.match are not counted, since they reach the
// experiment whatever the percentage.
func TrafficPercentOverLimit(spec *ExperimentSpec, limit int32) string {
	if spec.Traffic != TrafficModeSplit || limit <= 0 || limit >= 100 {
		return ""
	}
	percent := DefaultTrafficPercent
	if spec.TrafficPercent != nil {
		percent = *spec.TrafficPercent
	}
	if percent <= limit {
		return ""
	}
	return fmt.Sprintf("spec.trafficPercent %d is above the cluster limit of %d", percent, limit)
}
