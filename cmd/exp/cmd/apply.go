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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	// apiVersionExpo and kindExperiment are filled in by expo, so experiment files omit them.
	apiVersionExpo = "expo.aleynikov.org/v1"
	kindExperiment = "Experiment"
)

// ApplyFile is the short experiment file read by expo apply and expo lint. Its
// keys are the Experiment spec fields, flattened to the top level, plus optional
// name, namespace and mode. The name is short in both modes: expo adds the
// experiment-dyn- or experiment-syn- prefix that matches mode. apiVersion and
// kind are supplied by expo.
type ApplyFile struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Mode      string `json:"mode,omitempty"`
	// Clusters lists the clusters that run the experiment. It is the short name
	// for spec.targetClusters.
	Clusters []string `json:"clusters,omitempty"`
	experimentalv1.ExperimentSpec
}

// ParseApplyFile decodes a file that holds exactly one experiment.
func ParseApplyFile(data []byte) (*ApplyFile, error) {
	files, err := ParseApplyFiles(data)
	if err != nil {
		return nil, err
	}
	if len(files) != 1 {
		return nil, fmt.Errorf("expected one experiment, found %d; use ParseApplyFiles for a list", len(files))
	}
	return files[0], nil
}

// ParseApplyFiles decodes an experiment file that has no config/globals.yaml
// beneath it. See ParseApplyFilesWith.
func ParseApplyFiles(data []byte) ([]*ApplyFile, error) {
	return ParseApplyFilesWith(data, nil)
}

// ParseApplyFilesWith decodes an experiment file. A file is either one
// experiment, with its keys at the top level, or a list under experiments:. A
// file may also have a globals block. Its values override configGlobals, from
// config/globals.yaml, and each entry's own keys override both. The shape
// matches the Helm values files that expo lint reads. Unknown keys are errors,
// except the chart-only globals keys, which expo ignores.
func ParseApplyFilesWith(data []byte, configGlobals map[string]any) ([]*ApplyFile, error) {
	var top map[string]any
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("failed to parse experiment file: %w", err)
	}
	for _, key := range []string{"apiVersion", "kind"} {
		if _, ok := top[key]; ok {
			return nil, fmt.Errorf("%s is filled in by expo; remove it from the experiment file", key)
		}
	}

	fileGlobals, err := globalsFromTop(top)
	if err != nil {
		return nil, err
	}
	defaults := mergeDefaults(configGlobals, fileGlobals)

	list, isList := top[keyExperiments]
	if !isList {
		entry := make(map[string]any, len(top))
		for k, v := range top {
			if k != keyGlobals {
				entry[k] = v
			}
		}
		file, err := decodeApplyEntry(mergeEntry(defaults, entry))
		if err != nil {
			return nil, fmt.Errorf("failed to parse experiment file: %w", err)
		}
		return []*ApplyFile{file}, nil
	}

	for key := range top {
		if key != keyExperiments && key != keyGlobals {
			return nil, fmt.Errorf("unknown top-level key %q; a list file holds only globals and experiments", key)
		}
	}
	items, ok := list.([]any)
	if !ok || len(items) == 0 {
		return nil, errors.New("experiments must be a non-empty list")
	}
	files := make([]*ApplyFile, 0, len(items))
	for i, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("experiments[%d]: must be a map", i)
		}
		file, err := decodeApplyEntry(mergeEntry(defaults, entry))
		if err != nil {
			return nil, fmt.Errorf("experiments[%d]: %w", i, err)
		}
		files = append(files, file)
	}
	return files, nil
}

// decodeApplyEntry decodes one merged entry into an ApplyFile. Chart-only
// globals keys are dropped first, and unknown keys are errors.
func decodeApplyEntry(merged map[string]any) (*ApplyFile, error) {
	var file ApplyFile
	if err := decodeStrict(withoutChartOnly(merged), &file); err != nil {
		return nil, err
	}
	return &file, nil
}

// decodeStrict decodes one decoded YAML value into target, rejecting unknown keys.
func decodeStrict(value any, target any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("failed to re-encode value: %w", err)
	}
	return yaml.UnmarshalStrict(data, target)
}

// BuildExperiment turns a short experiment file into a dynamic Experiment. The
// short name defaults to the branch-derived name, the namespace defaults to
// defaultNs, and unset fields take the same defaults as expo create. Synced
// entries are rendered by the Helm chart, so they are refused here.
func BuildExperiment(file *ApplyFile, defaultNs string) (*experimentalv1.Experiment, error) {
	if file.Branch == "" {
		return nil, errors.New("branch is required")
	}
	mode := file.Mode
	if mode == "" {
		mode = modeDynamic
	}
	if mode == modeSynced {
		return nil, errors.New("mode: synced is rendered by the Helm chart from values files, " +
			"not applied; expo apply creates dynamic experiments (check synced entries with expo lint)")
	}
	if mode != modeDynamic {
		return nil, fmt.Errorf("mode must be synced or dynamic, got %q", mode)
	}

	short := file.Name
	if short == "" {
		short = shortNameFromBranch(file.Branch)
	}
	name, err := renderedName(short, mode)
	if err != nil {
		return nil, err
	}

	namespace := defaultNs
	if file.Namespace != "" {
		namespace = file.Namespace
	}

	spec := file.ExperimentSpec
	if len(file.Clusters) > 0 {
		if len(spec.TargetClusters) > 0 {
			return nil, errors.New("set clusters or targetClusters, not both")
		}
		spec.TargetClusters = file.Clusters
	}
	if spec.WorkloadType == "" {
		spec.WorkloadType = experimentalv1.WorkloadTypeDeployment
	}
	if spec.Traffic == "" {
		spec.Traffic = experimentalv1.TrafficModeNone
	}
	if spec.Replicas == nil {
		spec.Replicas = new(int32(1))
	}
	if spec.Enabled == nil {
		spec.Enabled = new(true)
	}

	return &experimentalv1.Experiment{
		TypeMeta: metav1.TypeMeta{APIVersion: apiVersionExpo, Kind: kindExperiment},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: spec,
	}, nil
}

// NewApplyCmd creates the apply command, which takes an experiment file and
// creates or updates the Experiment it describes.
func NewApplyCmd() *cobra.Command {
	opts := &ApplyOptions{Namespace: defaultNamespace}

	cmd := &cobra.Command{
		Use:   "apply -f <file>",
		Short: "Create or update an experiment from a short experiment file",
		Long: `Create or update an experiment from a short experiment file.

The file holds the experiment spec fields at the top level. The name defaults
to the branch-derived name, and expo adds apiVersion, kind and the
experiment-dyn- prefix. Use "-" to read from stdin.

Example experiment.yaml:
  branch: feature/checkout-v2
  traffic: split
  trafficPercent: 5
  host: api.example.com
  ttl: 7d

Example:
  expo apply -f experiment.yaml
  expo apply -f experiment.yaml --dry-run`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runApply(cmd.Context(), opts, cmd.OutOrStdout(), cmd.InOrStdin())
		},
	}

	cmd.Flags().StringVarP(&opts.File, "file", "f", "", "Experiment file, or - for stdin")
	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Namespace when the file does not set one")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Validate and print the full Experiment without applying it")
	cmd.Flags().StringVar(&opts.Globals, "globals", "", "Globals file; default is the nearest config/globals.yaml")
	_ = cmd.MarkFlagRequired("file")

	return cmd
}

// ApplyOptions holds the options for the apply command.
type ApplyOptions struct {
	File      string
	Namespace string
	DryRun    bool
	// Globals is the globals file. Empty means the nearest config/globals.yaml.
	Globals string
}

func runApply(ctx context.Context, opts *ApplyOptions, out io.Writer, in io.Reader) error {
	return runApplyWith(ctx, opts, out, in, newClient)
}

// runApplyWith reads, validates and applies the experiment file. newC supplies
// the cluster client; it is not called for --dry-run.
func runApplyWith(ctx context.Context, opts *ApplyOptions, out io.Writer, in io.Reader,
	newC func() (client.Client, error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	exps, issues, err := loadApplyExperiments(opts, in)
	for _, issue := range issues {
		_, _ = fmt.Fprintf(out, "    %s\n", issue)
	}
	if err != nil {
		return err
	}

	if opts.DryRun {
		for i, exp := range exps {
			manifest, err := yaml.Marshal(exp)
			if err != nil {
				return fmt.Errorf("failed to render experiment: %w", err)
			}
			if i > 0 {
				_, _ = fmt.Fprintln(out, "---")
			}
			_, _ = fmt.Fprintf(out, "%s", manifest)
		}
		_, _ = fmt.Fprintf(out, "# dry-run: %d experiment(s) valid, not applied\n", len(exps))
		return nil
	}

	c, err := newC()
	if err != nil {
		return err
	}
	for _, exp := range exps {
		verb, err := applyExperiment(ctx, c, exp)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "experiment/%s %s in %s\n", exp.Name, verb, exp.Namespace)
		// Applying a file does not restart an experiment that Expo
		// stopped, so a user who expects it to run is told.
		if hint := restartHint(exp); hint != "" {
			_, _ = fmt.Fprintf(out, "    warning: %s\n", hint)
		}
	}
	return nil
}

// loadApplyExperiment reads and validates the experiment file. It returns the
// lint issues it found; an error means the experiment must not be applied.
func loadApplyExperiments(opts *ApplyOptions, in io.Reader) ([]*experimentalv1.Experiment, []string, error) {
	data, err := readExperimentFile(opts.File, in)
	if err != nil {
		return nil, nil, err
	}
	configGlobals, err := resolveGlobals(opts.Globals, opts.File)
	if err != nil {
		return nil, nil, err
	}
	files, err := ParseApplyFilesWith(data, configGlobals)
	if err != nil {
		return nil, nil, err
	}

	var exps []*experimentalv1.Experiment
	var issues []string
	invalid := 0
	for i, file := range files {
		exp, err := BuildExperiment(file, opts.Namespace)
		if err != nil {
			if len(files) > 1 {
				return nil, nil, fmt.Errorf("experiments[%d]: %w", i, err)
			}
			return nil, nil, err
		}
		exps = append(exps, exp)
		found := validateExperiment(exp)
		for _, msg := range found {
			issues = append(issues, formatIssue(exp.Name, msg))
		}
		invalid += len(errorIssues(found))
	}
	if invalid > 0 {
		return nil, issues, fmt.Errorf("%d issue(s) in the experiment file; nothing was applied", invalid)
	}
	return exps, issues, nil
}

// applyExperiment creates the Experiment, or replaces the spec of the existing
// one, and reports which happened. Status and metadata owned by the cluster are
// kept. desired becomes the stored Experiment.
func applyExperiment(ctx context.Context, c client.Client, desired *experimentalv1.Experiment) (string, error) {
	current := &experimentalv1.Experiment{}
	key := types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}
	err := c.Get(ctx, key, current)
	switch {
	case apierrors.IsNotFound(err):
		if err := c.Create(ctx, desired); err != nil {
			return "", fmt.Errorf("failed to create experiment %s in %s: %w", desired.Name, desired.Namespace, err)
		}
		return "created", nil
	case err != nil:
		return "", fmt.Errorf("failed to get experiment %s in %s: %w", desired.Name, desired.Namespace, err)
	}

	current.Spec = desired.Spec
	if err := c.Update(ctx, current); err != nil {
		return "", fmt.Errorf("failed to update experiment %s in %s: %w", desired.Name, desired.Namespace, err)
	}
	current.DeepCopyInto(desired)
	return "configured", nil
}

// readExperimentFile reads the experiment file, or stdin for "-".
func readExperimentFile(path string, in io.Reader) ([]byte, error) {
	if path == "-" {
		data, err := io.ReadAll(in)
		if err != nil {
			return nil, fmt.Errorf("failed to read stdin: %w", err)
		}
		return bytes.TrimSpace(data), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read experiment file: %w", err)
	}
	return data, nil
}
