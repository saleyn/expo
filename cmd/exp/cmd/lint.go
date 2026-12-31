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

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/util/validation"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	// expectedAPIVersion is the apiVersion Experiment manifests must declare
	expectedAPIVersion = "expo.aleynikov.org/v1"

	modeSynced  = "synced"
	modeDynamic = "dynamic"

	// defaultWorkloadType is used when a Helm experiment does not set workloadType
	defaultWorkloadType = "Deployment"

	// warningPrefix marks a lint message that is reported but does not fail the lint
	warningPrefix = "warning: "
)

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
  expo lint experiments/checkout-v2.yaml
  expo lint experiments/
  expo lint --recursive experiments/
  cat experiment.yaml | expo lint -`,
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
	cmd.Flags().String("globals", "", "Globals file; default is the nearest config/globals.yaml")
	cmd.Flags().String("traffic-backend", "", "Traffic backend of the target cluster (nginx or gateway); "+
		"without it, split fields that not every backend honors are warnings")

	return cmd
}

func runLint(cmd *cobra.Command, args []string) error {
	recursive, _ := cmd.Flags().GetBool("recursive")
	globalsFlag, _ := cmd.Flags().GetString("globals")
	lintTrafficBackend, _ = cmd.Flags().GetString("traffic-backend")
	switch lintTrafficBackend {
	case "", experimentalv1.TrafficBackendNginx, experimentalv1.TrafficBackendGateway:
	default:
		return fmt.Errorf("unknown traffic backend %q: use %s or %s", lintTrafficBackend,
			experimentalv1.TrafficBackendNginx, experimentalv1.TrafficBackendGateway)
	}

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
		configGlobals, err := resolveGlobals(globalsFlag, path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		issues, docs, err := lintFileWith(path, configGlobals)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		totalDocs += docs

		errs := errorIssues(issues)
		if len(errs) == 0 {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "✓ %s (%d experiment(s)) - OK\n", path, docs)
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "✗ %s\n", path)
		}
		for _, issue := range issues {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "    %s\n", issue)
		}
		totalIssues += len(errs)
	}

	if totalIssues > 0 {
		return fmt.Errorf("lint failed: %d issue(s) in %d experiment(s)", totalIssues, totalDocs)
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n✓ Validation passed - %d experiment(s) are valid\n", totalDocs)
	return nil
}

// formatIssue prefixes a message with the experiment label. A warning keeps
// its warning prefix in front, so it stays identifiable after labelling.
func formatIssue(label, msg string) string {
	if rest, ok := strings.CutPrefix(msg, warningPrefix); ok {
		return warningPrefix + label + ": " + rest
	}
	return label + ": " + msg
}

// errorIssues returns the issues that fail the lint. Warnings are excluded.
func errorIssues(issues []string) []string {
	var errs []string
	for _, issue := range issues {
		if !strings.HasPrefix(issue, warningPrefix) {
			errs = append(errs, issue)
		}
	}
	return errs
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

	slices.Sort(files)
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
	configGlobals, err := resolveGlobals("", path)
	if err != nil {
		return nil, 0, err
	}
	return lintFileWith(path, configGlobals)
}

// lintFileWith lints a file with configGlobals, the globals from
// config/globals.yaml, beneath the file's own globals block.
func lintFileWith(path string, configGlobals map[string]any) ([]string, int, error) {
	var reader io.Reader
	if path == "-" {
		reader = os.Stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = f.Close() }()
		reader = f
	}

	var issues []string
	docs := 0
	// defaults holds the globals that apply to the entries of the document
	// being read: config globals first, then the file's own globals block.
	defaults := configGlobals

	decoder := k8syaml.NewYAMLOrJSONDecoder(reader, 4096)

	for {
		// Read raw JSON value to handle both maps and arrays
		var rawValue any
		if err := decoder.Decode(&rawValue); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, docs, fmt.Errorf("failed to parse YAML: %w", err)
		}

		// Handle different input types
		switch v := rawValue.(type) {
		case map[string]any:
			fileGlobals, err := globalsFromTop(v)
			if err != nil {
				return nil, docs, err
			}
			defaults = mergeDefaults(configGlobals, fileGlobals)

			// Check for experiments array within the map
			if list, isList := v[keyExperiments]; isList {
				for _, key := range slices.Sorted(maps.Keys(v)) {
					if key != keyExperiments && key != keyGlobals {
						issues = append(issues, fmt.Sprintf(
							"unknown top-level key %q; a list file holds only globals and experiments", key))
					}
				}
				expsRaw, ok := list.([]any)
				if !ok || len(expsRaw) == 0 {
					issues = append(issues, "experiments must be a non-empty list")
				}
				for _, expRaw := range expsRaw {
					if expMap, ok := expRaw.(map[string]any); ok {
						docs++
						issues = append(issues, lintEntry(mergeEntry(defaults, expMap), docs)...)
					}
				}
			} else if v["apiVersion"] != nil || v["kind"] != nil {
				// Treat as native Experiment CR
				docs++
				var exp experimentalv1.Experiment
				if err := decodeMap(&exp, v); err != nil {
					issues = append(issues, fmt.Sprintf("experiment %d: failed to decode: %v", docs, err))
					continue
				}
				label := exp.Name
				if label == "" {
					label = fmt.Sprintf("experiment %d", docs)
				}
				for _, msg := range validateExperiment(&exp) {
					issues = append(issues, formatIssue(label, msg))
				}
			} else if entry := withoutKey(v, keyGlobals); len(entry) > 0 && isExperimentEntry(v) {
				// A short file with one experiment at the top level, as expo
				// apply reads it. A file with only a globals block holds no
				// experiment, and a document with neither globals nor any
				// experiment key is not an experiment file, so it is skipped.
				docs++
				issues = append(issues, lintEntry(mergeEntry(defaults, entry), docs)...)
			}

		case []any:
			// Direct array of experiments
			for _, expRaw := range v {
				if expMap, ok := expRaw.(map[string]any); ok {
					docs++
					issues = append(issues, lintEntry(mergeEntry(defaults, expMap), docs)...)
				}
			}
		}
	}

	return issues, docs, nil
}

// Name prefixes. The file carries one short name; the mode chooses the prefix.
const (
	prefixDynamic = "experiment-dyn-"
	prefixSynced  = "experiment-syn-"
)

// renderedName returns the name an entry gets in the given mode. The short name
// must not carry a prefix, because expo adds the one that matches the mode.
func renderedName(short, mode string) (string, error) {
	if short == "" {
		return "", fmt.Errorf("name is required")
	}
	if strings.HasPrefix(short, prefixDynamic) || strings.HasPrefix(short, prefixSynced) {
		return "", fmt.Errorf("name %q must not include the %s or %s prefix; expo adds it from mode",
			short, prefixDynamic, prefixSynced)
	}
	if mode == modeSynced {
		return prefixSynced + short, nil
	}
	return prefixDynamic + short, nil
}

// lintEntry checks one merged short-format entry, the n-th experiment of its
// file. Issues are labelled with the rendered name, or "experiment n" when
// the entry has no name.
func lintEntry(merged map[string]any, n int) []string {
	exp, issues := mapToExperiment(merged, "")
	issues = append(issues, validateExperiment(&exp)...)
	label := exp.Name
	if label == "" {
		label = fmt.Sprintf("experiment %d", n)
	}
	out := make([]string, 0, len(issues))
	for _, msg := range issues {
		out = append(out, formatIssue(label, msg))
	}
	return out
}

// withoutKey returns a copy of m without key.
func withoutKey(m map[string]any, key string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if k != key {
			out[k] = v
		}
	}
	return out
}

// isExperimentEntry reports whether a top-level map is meant as a short
// experiment file: it has a globals block or at least one experiment key.
// Such a map is then checked strictly, so a misspelled key is reported.
func isExperimentEntry(m map[string]any) bool {
	if _, ok := m[keyGlobals]; ok {
		return true
	}
	for key := range m {
		if entryKeys[key] {
			return true
		}
	}
	return false
}

// entryKeys holds the keys an experiment entry may carry: the JSON names of
// ApplyFile's fields, the embedded spec included. expo apply decodes entries
// into ApplyFile strictly, so lint accepts exactly the keys that apply does.
var entryKeys = jsonFieldNames(reflect.TypeFor[ApplyFile]())

// jsonFieldNames returns the JSON names of a struct type's fields, descending
// into embedded structs.
func jsonFieldNames(t reflect.Type) map[string]bool {
	keys := make(map[string]bool)
	for f := range t.Fields() {
		if f.Anonymous {
			maps.Copy(keys, jsonFieldNames(f.Type))
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// mapToExperiment converts a Helm values experiment map to an Experiment struct,
// merging experiment-specific values with global defaults.
// Defaults are applied for: workloadType, traffic, trafficPercent, replicas, mode.
func mapToExperiment(m map[string]any, globalMode string) (experimentalv1.Experiment, []string) {
	exp := experimentalv1.Experiment{}
	var issues []string
	for _, key := range slices.Sorted(maps.Keys(withoutChartOnly(m))) {
		if !entryKeys[key] {
			issues = append(issues, fmt.Sprintf("unknown key %q", key))
		}
	}

	// Apply mode: experiment override > global default > "dynamic", as in expo
	// apply and the chart. The mode is read first, because it chooses the prefix
	// of the rendered name.
	mode := globalMode
	if modeVal, ok := m["mode"].(string); ok {
		mode = modeVal
	}
	if mode == "" {
		mode = modeDynamic
	}

	name, hasName := m[keyName].(string)
	if !hasName {
		// Without a name, the short name comes from the branch, as in expo
		// apply and the Helm chart.
		if branch, ok := m[keyBranch].(string); ok && branch != "" {
			name, hasName = shortNameFromBranch(branch), true
		}
	}
	if hasName {
		// A rejected name is kept as written, so the only issue reported is the
		// prefix error rather than a cascade of name errors.
		exp.Name = name
		if rendered, err := renderedName(name, mode); err != nil {
			issues = append(issues, err.Error())
		} else {
			exp.Name = rendered
		}
	}
	if branch, ok := m["branch"].(string); ok {
		exp.Spec.Branch = branch
	}
	if raw, ok := m["clusters"].([]any); ok {
		for _, c := range raw {
			if name, ok := c.(string); ok {
				exp.Spec.TargetClusters = append(exp.Spec.TargetClusters, name)
			}
		}
	}
	if exp.Labels == nil {
		exp.Labels = make(map[string]string)
	}
	exp.Labels["_mode"] = mode

	// Apply workloadType: experiment override > global default > "Deployment"
	wt := defaultWorkloadType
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

	// Apply trafficPercent: experiment override > global default; split mode
	// falls back to DefaultTrafficPercent, other modes leave it unset.
	if tpVal, ok := m["trafficPercent"].(float64); ok {
		tp := int32(tpVal)
		exp.Spec.TrafficPercent = &tp
	} else if exp.Spec.Traffic == experimentalv1.TrafficModeSplit {
		tp := experimentalv1.DefaultTrafficPercent
		exp.Spec.TrafficPercent = &tp
	}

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

	// The remaining spec keys are decoded as the CRD names them, so lint checks
	// the same fields that expo apply and the chart use.
	var rest experimentalv1.ExperimentSpec
	if data, err := json.Marshal(withoutChartOnly(m)); err != nil {
		issues = append(issues, fmt.Sprintf("failed to encode entry: %v", err))
	} else if err := json.Unmarshal(data, &rest); err != nil {
		issues = append(issues, fmt.Sprintf("failed to decode spec fields: %v", err))
	}
	exp.Spec.Image = rest.Image
	exp.Spec.BaselineSelector = rest.BaselineSelector
	exp.Spec.Config = rest.Config
	exp.Spec.Match = rest.Match
	exp.Spec.SelectByHeader = rest.SelectByHeader
	exp.Spec.SplitBy = rest.SplitBy
	exp.Spec.Router = rest.Router
	exp.Spec.ExperimentGroup = rest.ExperimentGroup
	exp.Spec.Enabled = rest.Enabled
	exp.Spec.DisableOnMerge = rest.DisableOnMerge
	exp.Spec.GitProvider = rest.GitProvider
	exp.Spec.Repository = rest.Repository
	exp.Spec.GitWebhookSecret = rest.GitWebhookSecret
	if len(exp.Spec.TargetClusters) == 0 {
		exp.Spec.TargetClusters = rest.TargetClusters
	}

	return exp, issues
}

// decodeMap decodes a native Experiment CR map into an Experiment. It goes
// through JSON so every field is mapped by the CRD's own json names (metadata,
// apiVersion, kind, spec), not a hand-maintained subset.
func decodeMap(exp *experimentalv1.Experiment, m map[string]any) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, exp)
}

// validateExperiment applies the CRD's field constraints and the controller's
// semantic rules to a single Experiment, returning one message per problem.
// It is the shared core behind `expo lint` and `expo create --dry-run`.
//
// It also handles Helm values format (with mode field) in addition to native Experiment CRs.
func validateExperiment(exp *experimentalv1.Experiment) []string {
	mode := experimentMode(exp)

	issues := validateTypeMeta(exp)
	issues = append(issues, validateModeRules(exp, mode)...)
	issues = append(issues, validateRequiredFields(exp, mode)...)
	issues = append(issues, validateSpecValues(exp)...)
	issues = append(issues, validateBackendFields(exp)...)
	return issues
}

// lintTrafficBackend is the --traffic-backend value of the running lint.
var lintTrafficBackend string

// validateBackendFields reports split fields that the target backend cannot
// honor. With --traffic-backend they are errors, as admission rejects them;
// without it, the cluster is unknown, so a field not every backend honors is a
// warning. An external router is the same in every cluster, so what it does not
// honor is always an error.
func validateBackendFields(exp *experimentalv1.Experiment) []string {
	msgs := experimentalv1.UnsupportedSplitFields(&exp.Spec, lintTrafficBackend)
	if lintTrafficBackend == "" && !experimentalv1.RoutedExternally(&exp.Spec) {
		for i := range msgs {
			msgs[i] = warningPrefix + msgs[i]
		}
	}
	return msgs
}

// experimentMode returns the mode passed in by the parser through the "_mode"
// label marker, which is removed from the labels. It defaults to dynamic.
func experimentMode(exp *experimentalv1.Experiment) string {
	var mode string // "synced", "dynamic", or "" (not specified)
	if exp.Labels != nil {
		if m, ok := exp.Labels["_mode"]; ok {
			mode = m
			delete(exp.Labels, "_mode") // Clean up marker
		}
	}
	if mode == "" {
		mode = modeDynamic // Default for Experiment CRs (native K8s resources are always dynamic)
	}
	return mode
}

// validateTypeMeta checks apiVersion and kind when the manifest declares them.
func validateTypeMeta(exp *experimentalv1.Experiment) []string {
	var issues []string
	if exp.Kind != "" && exp.Kind != "Experiment" {
		issues = append(issues, fmt.Sprintf("kind must be \"Experiment\", got %q", exp.Kind))
	}
	if exp.APIVersion != "" && exp.APIVersion != expectedAPIVersion {
		issues = append(issues, fmt.Sprintf("apiVersion must be %q, got %q", expectedAPIVersion, exp.APIVersion))
	}
	return issues
}

// validateModeRules checks the mode value and warns about fields that do not
// apply in that mode.
func validateModeRules(exp *experimentalv1.Experiment, mode string) []string {
	var issues []string
	if mode != "" && mode != modeSynced && mode != modeDynamic {
		issues = append(issues, fmt.Sprintf("spec.mode must be synced or dynamic, got %q", mode))
	}

	if mode == modeSynced {
		if exp.Spec.TTL != nil {
			issues = append(issues, warningPrefix+"spec.ttl is ignored in synced mode (Git owns expiry, not Expo)")
		}
		// A synced experiment is plain objects with no controller behind them, so
		// nothing sets up the group's tag routing.
		if exp.Spec.ExperimentGroup != nil && *exp.Spec.ExperimentGroup != "" {
			issues = append(issues, warningPrefix+
				"spec.experimentGroup is ignored in synced mode (tag propagation needs the controller); use mode: dynamic")
		}
		if exp.Spec.SelectByHeader {
			issues = append(issues, "spec.selectByHeader is not supported in synced mode "+
				"(it needs the controller); use mode: dynamic")
		}
		if exp.Spec.SplitBy == experimentalv1.SplitByUser {
			issues = append(issues, "spec.splitBy: user is not supported in synced mode "+
				"(it needs the controller); use mode: dynamic")
		}
		if exp.Spec.Router != "" {
			issues = append(issues, "spec.router is not supported in synced mode "+
				"(it needs the controller); use mode: dynamic")
		}
		// Warn if trafficPercent is set to a non-default value (indicates intent for dynamic control)
		if exp.Spec.TrafficPercent != nil && *exp.Spec.TrafficPercent != experimentalv1.DefaultTrafficPercent {
			issues = append(issues,
				warningPrefix+"spec.trafficPercent is static in synced mode; to adjust traffic dial live, use mode: dynamic")
		}
	}
	return issues
}

// validateRequiredFields checks metadata.name, the naming convention, and the
// required spec fields.
func validateRequiredFields(exp *experimentalv1.Experiment, mode string) []string {
	var issues []string

	// metadata.name is required by Kubernetes.
	if exp.Name == "" {
		issues = append(issues, "metadata.name is required")
	}

	// For dynamic mode (or unspecified), validate naming convention (experiment-dyn-*)
	if exp.Name != "" && mode != modeSynced && !strings.HasPrefix(exp.Name, "experiment-dyn-") {
		issues = append(issues, fmt.Sprintf(
			"metadata.name must follow convention: experiment-dyn-* (e.g., experiment-dyn-checkout-v2), got: %s",
			exp.Name))
	}

	// The name becomes part of the Service and StatefulSet pod names, so the
	// admission webhook rejects one that would make them too long.
	if exp.Name != "" && mode != modeSynced {
		if msg := experimentalv1.NameTooLong(exp.Name, exp.Spec.WorkloadType); msg != "" {
			issues = append(issues, msg)
		}
	}
	// Kubernetes refuses other characters in either mode.
	if exp.Name != "" {
		if msg := experimentalv1.NameInvalid(exp.Name); msg != "" {
			issues = append(issues, msg)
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
		issues = append(issues, fmt.Sprintf(
			"spec.workloadType must be Deployment or StatefulSet, got %q", exp.Spec.WorkloadType))
	}
	return issues
}

// validateRouter checks the value of spec.router, and that a split uses it.
func validateRouter(spec *experimentalv1.ExperimentSpec) []string {
	switch {
	case spec.Router == "":
		return nil
	case spec.Router != experimentalv1.RouterExternal:
		return []string{fmt.Sprintf("spec.router must be external or unset, got %q", spec.Router)}
	case spec.Traffic != experimentalv1.TrafficModeSplit:
		return []string{warningPrefix + "spec.router is ignored unless spec.traffic is \"split\""}
	}
	return nil
}

// validateSpecValues checks the traffic, replica, host, TTL, git provider and
// selector values of a single Experiment.
func validateSpecValues(exp *experimentalv1.Experiment) []string {
	var issues []string

	// spec.traffic: optional enum (defaults to none).
	switch exp.Spec.Traffic {
	case "", experimentalv1.TrafficModeNone, experimentalv1.TrafficModeSplit:
	default:
		issues = append(issues, fmt.Sprintf("spec.traffic must be none or split, got %q", exp.Spec.Traffic))
	}

	// spec.trafficPercent: 0-100 when set. Only split mode uses it.
	if exp.Spec.TrafficPercent != nil {
		if p := *exp.Spec.TrafficPercent; p < 0 || p > 100 {
			issues = append(issues, fmt.Sprintf("spec.trafficPercent must be between 0 and 100, got %d", p))
		}
		if exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
			traffic := exp.Spec.Traffic
			if traffic == "" {
				traffic = experimentalv1.TrafficModeNone
			}
			issues = append(issues, fmt.Sprintf(
				"%sspec.trafficPercent is ignored when spec.traffic is %q; only split mode uses it",
				warningPrefix, traffic))
		}
	}

	// spec.match: only split mode turns it into canary Ingress rules.
	if exp.Spec.Match != nil && exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
		traffic := exp.Spec.Traffic
		if traffic == "" {
			traffic = experimentalv1.TrafficModeNone
		}
		issues = append(issues, fmt.Sprintf(
			"%sspec.match is ignored when spec.traffic is %q; only split mode uses it",
			warningPrefix, traffic))
	}

	// spec.selectByHeader: only split mode has a host to choose it on.
	if exp.Spec.SelectByHeader && exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
		issues = append(issues, warningPrefix+"spec.selectByHeader is ignored unless spec.traffic is \"split\"")
	}
	switch exp.Spec.SplitBy {
	case "", experimentalv1.SplitByRequest, experimentalv1.SplitByUser:
	default:
		issues = append(issues, fmt.Sprintf("spec.splitBy must be request or user, got %q", exp.Spec.SplitBy))
	}
	if exp.Spec.SplitBy == experimentalv1.SplitByUser && exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
		issues = append(issues, warningPrefix+"spec.splitBy is ignored unless spec.traffic is \"split\"")
	}
	issues = append(issues, validateRouter(&exp.Spec)...)
	if msg := experimentalv1.SelectionNameReserved(exp); msg != "" {
		issues = append(issues, msg)
	}

	// spec.replicas: minimum 0 when set.
	if exp.Spec.Replicas != nil && *exp.Spec.Replicas < 0 {
		issues = append(issues, fmt.Sprintf("spec.replicas must be >= 0, got %d", *exp.Spec.Replicas))
	}

	// Semantic rule: split mode needs a host for the canary Ingress.
	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit && (exp.Spec.Host == nil || *exp.Spec.Host == "") {
		issues = append(issues, "spec.host is required when spec.traffic is \"split\"")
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
			issues = append(issues, fmt.Sprintf(
				"spec.gitProvider must be github, gitlab, or gitea, got %q", *exp.Spec.GitProvider))
		}
	}

	if err := experimentalv1.ValidateBaselineSelector(exp.Spec.BaselineSelector); err != nil {
		issues = append(issues, err.Error())
	}
	// spec.baselineSelector: warn if a key does not follow Kubernetes label conventions.
	for key := range exp.Spec.BaselineSelector {
		if !isValidLabelKey(key) {
			issues = append(issues, fmt.Sprintf(
				warningPrefix+"spec.baselineSelector key %q doesn't match Kubernetes label conventions "+
					"(should be lowercase alphanumeric with hyphens, after an optional prefix and /)", key))
		}
	}
	return issues
}

// isValidLabelKey checks if a string follows the convention for Kubernetes
// label keys: lowercase alphanumeric with hyphens and dots, after an optional
// prefix such as app.kubernetes.io/. Kubernetes also accepts uppercase letters
// and underscores, which is why a key that fails here is only a warning.
func isValidLabelKey(s string) bool {
	name := s
	if prefix, rest, ok := strings.Cut(s, "/"); ok {
		if len(validation.IsDNS1123Subdomain(prefix)) > 0 {
			return false
		}
		name = rest
	}
	return len(name) <= validation.DNS1123LabelMaxLength &&
		len(validation.IsDNS1123Subdomain(name)) == 0
}

// validateTTLFormat accepts exactly what the controller accepts: it calls the
// same parser, so compound values such as "1h30m" pass here too.
func validateTTLFormat(s string) error {
	d, err := experimentalv1.ParseTTL(s)
	if err != nil {
		return fmt.Errorf("unrecognized duration %q (use e.g. 7d, 48h, 1h30m, 60s): %w", s, err)
	}
	if d <= 0 {
		return fmt.Errorf("duration %q must be positive", s)
	}
	return nil
}
