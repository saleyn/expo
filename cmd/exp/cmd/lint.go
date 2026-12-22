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

package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// expectedAPIVersion is the apiVersion Experiment manifests must declare
const expectedAPIVersion = "expo.aleynikov.org/v1"

// NewLintCmd creates the lint command
func NewLintCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lint <path> [path...]",
		Short: "Validate experiment manifests without applying them",
		Long: `Lint checks Experiment YAML manifests for syntax and schema errors
before they reach the cluster. It applies the same field constraints the CRD
enforces at apply time (traffic mode, traffic percent, workload type, required
fields) plus the semantic rules the controller relies on, so a typo is caught
locally instead of silently rendering nothing.

Each argument may be a file or a directory. When it is a directory, every
'.yaml' and '.yml' file inside it is linted (use --recursive to descend into
subdirectories). Each file may contain multiple experiments separated by '---'.
Reads from stdin when the path is '-'.

Example:
  exp lint experiments/checkout-v2.yaml
  exp lint experiments/
  exp lint --recursive experiments/
  cat experiment.yaml | exp lint -`,
		Args: cobra.MinimumNArgs(1),
		// A lint failure is expected output, not a usage error, so don't dump
		// usage; main() prints the returned error.
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLint(cmd, args)
		},
	}

	cmd.Flags().BoolP("recursive", "R", false, "Recurse into subdirectories when a path is a directory")

	return cmd
}

func runLint(cmd *cobra.Command, args []string) error {
	recursive, _ := cmd.Flags().GetBool("recursive")

	paths, err := resolveLintPaths(args, recursive)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no YAML files found in the given path(s)")
	}

	totalIssues := 0
	totalDocs := 0

	for _, path := range paths {
		issues, docs, err := lintFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		totalDocs += docs

		if len(issues) == 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "✓ %s (%d experiment(s)) - OK\n", path, docs)
			continue
		}

		fmt.Fprintf(cmd.OutOrStdout(), "✗ %s\n", path)
		for _, issue := range issues {
			fmt.Fprintf(cmd.OutOrStdout(), "    %s\n", issue)
		}
		totalIssues += len(issues)
	}

	if totalIssues > 0 {
		return fmt.Errorf("lint failed: %d issue(s) in %d experiment(s)", totalIssues, totalDocs)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "\n✓ Validation passed - %d experiment(s) are valid\n", totalDocs)
	return nil
}

// resolveLintPaths expands the given arguments into a list of files to lint.
// A "-" (stdin) or a regular file is passed through as-is; a directory is
// expanded into its '.yaml'/'.yml' files, descending into subdirectories only
// when recursive is set.
func resolveLintPaths(args []string, recursive bool) ([]string, error) {
	var files []string

	for _, arg := range args {
		if arg == "-" {
			files = append(files, arg)
			continue
		}

		info, err := os.Stat(arg)
		if err != nil {
			return nil, err
		}

		if !info.IsDir() {
			files = append(files, arg)
			continue
		}

		dirFiles, err := collectYAMLFiles(arg, recursive)
		if err != nil {
			return nil, err
		}
		files = append(files, dirFiles...)
	}

	return files, nil
}

// collectYAMLFiles returns the '.yaml'/'.yml' files in dir, sorted, optionally
// descending into subdirectories.
func collectYAMLFiles(dir string, recursive bool) ([]string, error) {
	var files []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if !recursive && path != dir {
				return fs.SkipDir
			}
			return nil
		}
		if ext := strings.ToLower(filepath.Ext(path)); ext == ".yaml" || ext == ".yml" {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(files)
	return files, nil
}

// lintFile reads a YAML file (or stdin when path is "-") and validates every
// Experiment document it contains. It returns the human-readable issues found
// and the number of documents inspected.
//
// Supports formats:
// 1. Helm values: {globals: {mode: "..."}, experiments: [{...}, ...]}
// 2. Experiment array: [{name: "...", branch: "...", ...}, ...]
// 3. Native Experiment CR: apiVersion: expo.aleynikov.org/v1, kind: Experiment, ...
func lintFile(path string) ([]string, int, error) {
	var reader io.Reader
	if path == "-" {
		reader = os.Stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, 0, err
		}
		defer f.Close()
		reader = f
	}

	var issues []string
	docs := 0
	globalMode := ""

	decoder := k8syaml.NewYAMLOrJSONDecoder(reader, 4096)

	for {
		// Read raw JSON value to handle both maps and arrays
		var rawValue interface{}
		if err := decoder.Decode(&rawValue); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, docs, fmt.Errorf("failed to parse YAML: %w", err)
		}

		// Handle different input types
		switch v := rawValue.(type) {
		case map[string]interface{}:
			// Check for globals section
			if globals, ok := v["globals"].(map[string]interface{}); ok {
				if mode, ok := globals["mode"].(string); ok {
					globalMode = mode
				}
			}

			// Check for experiments array within the map
			if expsRaw, ok := v["experiments"].([]interface{}); ok {
				for _, expRaw := range expsRaw {
					if expMap, ok := expRaw.(map[string]interface{}); ok {
						docs++
						exp := mapToExperiment(expMap, globalMode)
						label := exp.Name
						if label == "" {
							label = fmt.Sprintf("experiment %d", docs)
						}
						for _, msg := range validateExperiment(&exp) {
							issues = append(issues, fmt.Sprintf("%s: %s", label, msg))
						}
					}
				}
			} else if v["apiVersion"] != nil || v["kind"] != nil {
				// Treat as native Experiment CR
				docs++
				var exp experimentalv1.Experiment
				if err := decodeMap(&exp, v); err == nil && exp.Spec.Branch != "" {
					label := exp.Name
					if label == "" {
						label = fmt.Sprintf("experiment %d", docs)
					}
					for _, msg := range validateExperiment(&exp) {
						issues = append(issues, fmt.Sprintf("%s: %s", label, msg))
					}
				}
			}

		case []interface{}:
			// Direct array of experiments
			for _, expRaw := range v {
				if expMap, ok := expRaw.(map[string]interface{}); ok {
					docs++
					exp := mapToExperiment(expMap, globalMode)
					label := exp.Name
					if label == "" {
						label = fmt.Sprintf("experiment %d", docs)
					}
					for _, msg := range validateExperiment(&exp) {
						issues = append(issues, fmt.Sprintf("%s: %s", label, msg))
					}
				}
			}
		}
	}

	return issues, docs, nil
}

// mapToExperiment converts a Helm values experiment map to an Experiment struct,
// merging experiment-specific values with global defaults.
// Defaults are applied for: workloadType, traffic, trafficPercent, replicas, mode.
func mapToExperiment(m map[string]interface{}, globalMode string) experimentalv1.Experiment {
	exp := experimentalv1.Experiment{}

	if name, ok := m["name"].(string); ok {
		exp.Name = name
	}
	if branch, ok := m["branch"].(string); ok {
		exp.Spec.Branch = branch
	}

	// Apply mode: experiment override > global default > "synced"
	mode := globalMode
	if modeVal, ok := m["mode"].(string); ok {
		mode = modeVal
	}
	if mode == "" {
		mode = "synced"
	}
	if exp.Labels == nil {
		exp.Labels = make(map[string]string)
	}
	exp.Labels["_mode"] = mode

	// Apply workloadType: experiment override > global default > "Deployment"
	wt := "Deployment"
	if wtVal, ok := m["workloadType"].(string); ok {
		wt = wtVal
	}
	exp.Spec.WorkloadType = experimentalv1.WorkloadType(wt)

	// Apply traffic: experiment override > global default > "none"
	traffic := "none"
	if trafficVal, ok := m["traffic"].(string); ok {
		traffic = trafficVal
	}
	exp.Spec.Traffic = experimentalv1.TrafficMode(traffic)

	// Apply trafficPercent: experiment override > global default > 10
	tp := int32(10)
	if tpVal, ok := m["trafficPercent"].(float64); ok {
		tp = int32(tpVal)
	}
	exp.Spec.TrafficPercent = &tp

	// Apply replicas: experiment override > global default > 1
	replicas := int32(1)
	if repVal, ok := m["replicas"].(float64); ok {
		replicas = int32(repVal)
	}
	exp.Spec.Replicas = &replicas

	if host, ok := m["host"].(string); ok {
		exp.Spec.Host = &host
	}
	if ttl, ok := m["ttl"].(string); ok {
		exp.Spec.TTL = &ttl
	}

	return exp
}

// decodeMap best-effort decodes a generic map into an Experiment struct.
func decodeMap(exp *experimentalv1.Experiment, m map[string]interface{}) error {
	if name, ok := m["name"].(string); ok {
		exp.Name = name
	}
	if kind, ok := m["kind"].(string); ok {
		exp.Kind = kind
	}
	if apiVersion, ok := m["apiVersion"].(string); ok {
		exp.APIVersion = apiVersion
	}
	// Add more field mapping as needed
	return nil
}

// validateExperiment applies the CRD's field constraints and the controller's
// semantic rules to a single Experiment, returning one message per problem.
// It is the shared core behind `exp lint` and `exp create --dry-run`.
//
// It also handles Helm values format (with mode field) in addition to native Experiment CRs.
func validateExperiment(exp *experimentalv1.Experiment) []string {
	var issues []string

	// Check for mode field (Helm values format). Store it for mode-specific validation.
	var mode string // "synced", "dynamic", or "" (not specified)
	if exp.Labels != nil {
		// Mode is passed via a label marker during parsing; extract it.
		if m, ok := exp.Labels["_mode"]; ok {
			mode = m
			delete(exp.Labels, "_mode") // Clean up marker
		}
	}
	if mode == "" {
		mode = "dynamic" // Default for Experiment CRs (native K8s resources are always dynamic)
	}

	// apiVersion / kind, when the manifest declares them.
	if exp.Kind != "" && exp.Kind != "Experiment" {
		issues = append(issues, fmt.Sprintf("kind must be \"Experiment\", got %q", exp.Kind))
	}
	if exp.APIVersion != "" && exp.APIVersion != expectedAPIVersion {
		issues = append(issues, fmt.Sprintf("apiVersion must be %q, got %q", expectedAPIVersion, exp.APIVersion))
	}

	// Validate mode field (from Helm values).
	if mode != "" && mode != "synced" && mode != "dynamic" {
		issues = append(issues, fmt.Sprintf("spec.mode must be synced or dynamic, got %q", mode))
	}

	// Mode-specific validation: warn about dynamic-only fields in synced mode
	if mode == "synced" {
		if exp.Spec.TTL != nil {
			issues = append(issues, fmt.Sprintf("spec.ttl is ignored in synced mode (Git owns expiry, not Expo)"))
		}
		// Warn if trafficPercent is set to a non-default value (indicates intent for dynamic control)
		if exp.Spec.TrafficPercent != nil && *exp.Spec.TrafficPercent != 10 {
			issues = append(issues, fmt.Sprintf("spec.trafficPercent is static in synced mode; to adjust traffic dial live, use mode: dynamic"))
		}
	}

	// metadata.name is required by Kubernetes.
	if exp.Name == "" {
		issues = append(issues, "metadata.name is required")
	}

	// For dynamic mode (or unspecified), validate naming convention (experiment-dyn-*)
	if mode != "synced" {
		if !strings.HasPrefix(exp.Name, "experiment-dyn-") {
			issues = append(issues, fmt.Sprintf("spec.name must follow convention: experiment-dyn-* (e.g., experiment-dyn-checkout-v2), got: %s", exp.Name))
		}
	}

	// spec.branch: required, MinLength=1.
	if exp.Spec.Branch == "" {
		issues = append(issues, "spec.branch is required")
	}

	// spec.workloadType: required enum.
	switch exp.Spec.WorkloadType {
	case "":
		issues = append(issues, "spec.workloadType is required (must be Deployment or StatefulSet)")
	case experimentalv1.WorkloadTypeDeployment, experimentalv1.WorkloadTypeStatefulSet:
	default:
		issues = append(issues, fmt.Sprintf("spec.workloadType must be Deployment or StatefulSet, got %q", exp.Spec.WorkloadType))
	}

	// spec.traffic: optional enum (defaults to none).
	switch exp.Spec.Traffic {
	case "", experimentalv1.TrafficModeNone, experimentalv1.TrafficModeSplit, experimentalv1.TrafficModeAll:
	default:
		issues = append(issues, fmt.Sprintf("spec.traffic must be none, split, or all, got %q", exp.Spec.Traffic))
	}

	// spec.trafficPercent: 0-100 when set.
	if exp.Spec.TrafficPercent != nil {
		if p := *exp.Spec.TrafficPercent; p < 0 || p > 100 {
			issues = append(issues, fmt.Sprintf("spec.trafficPercent must be between 0 and 100, got %d", p))
		}
	}

	// spec.replicas: minimum 0 when set.
	if exp.Spec.Replicas != nil && *exp.Spec.Replicas < 0 {
		issues = append(issues, fmt.Sprintf("spec.replicas must be >= 0, got %d", *exp.Spec.Replicas))
	}

	// Semantic rule: split mode needs a host for the canary Ingress.
	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit {
		if exp.Spec.Host == nil || *exp.Spec.Host == "" {
			issues = append(issues, "spec.host is required when spec.traffic is \"split\"")
		}
	}

	// spec.ttl: must be a parseable duration when set.
	if exp.Spec.TTL != nil {
		if err := validateTTLFormat(*exp.Spec.TTL); err != nil {
			issues = append(issues, fmt.Sprintf("spec.ttl is invalid: %v", err))
		}
	}

	// spec.gitProvider: must match a supported provider when set.
	if exp.Spec.GitProvider != nil && *exp.Spec.GitProvider != "" {
		switch *exp.Spec.GitProvider {
		case "github", "gitlab", "gitea":
		default:
			issues = append(issues, fmt.Sprintf("spec.gitProvider must be github, gitlab, or gitea, got %q", *exp.Spec.GitProvider))
		}
	}

	// spec.baselineSelector validation: warn if selector appears suspicious
	if exp.Spec.BaselineSelector != nil && len(exp.Spec.BaselineSelector) > 0 {
		// Check for common suspicious patterns
		for key := range exp.Spec.BaselineSelector {
			// Warn if key doesn't follow Kubernetes label conventions
			if !isValidLabelKey(key) {
				issues = append(issues, fmt.Sprintf("warning: spec.baselineSelector key %q doesn't match Kubernetes label conventions (should be lowercase alphanumeric with hyphens)", key))
			}
		}
	}

	return issues
}

// isValidLabelKey checks if a string is a valid Kubernetes label key
// Valid keys must be alphanumeric (lowercase) with optional hyphens and dots
func isValidLabelKey(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for _, ch := range s {
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.') {
			return false
		}
	}
	// Must start and end with alphanumeric
	return (s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')
}

// validateTTLFormat mirrors the controller's duration parsing: it accepts the
// day suffix "d" in addition to Go's native h/m/s units.
func validateTTLFormat(s string) error {
	if s == "" {
		return fmt.Errorf("empty duration string")
	}

	unit := s[len(s)-1:]
	switch unit {
	case "d", "h", "m", "s":
	default:
		if _, err := time.ParseDuration(s); err != nil {
			return fmt.Errorf("unrecognized duration %q (use e.g. 7d, 48h, 30m, 60s)", s)
		}
		return nil
	}

	num := strings.TrimSuffix(s, unit)
	if _, err := strconv.ParseFloat(num, 64); err != nil {
		return fmt.Errorf("unrecognized duration %q (use e.g. 7d, 48h, 30m, 60s)", s)
	}
	return nil
}
