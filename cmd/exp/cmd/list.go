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
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// ListOptions holds options for the list command
type ListOptions struct {
	Namespace string
	Output    string
}

// NewListCmd creates the list command
func NewListCmd() *cobra.Command {
	opts := &ListOptions{
		Namespace: defaultNamespace,
		Output:    "table",
	}

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List experiments",
		Long: `List all experiments in a namespace.
Shows experiment name, phase, enabled state, traffic mode, pod readiness, TTL and age.

Example:
  expo list
  expo list -n production
  expo list -o json`,
		Aliases: []string{"ls"},
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			return runList(context.Background(), c, opts, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVarP(&opts.Output, "output", "o", opts.Output, "Output format (table or json)")

	return cmd
}

func runList(ctx context.Context, c client.Client, opts *ListOptions, out io.Writer) error {
	if opts.Output != outputTable && opts.Output != outputJSON {
		return fmt.Errorf("unknown output format: %s", opts.Output)
	}

	list := &experimentalv1.ExperimentList{}
	if err := c.List(ctx, list, client.InNamespace(opts.Namespace)); err != nil {
		return fmt.Errorf("failed to list experiments in %s: %w", opts.Namespace, err)
	}
	items := list.Items
	sortByName(items)

	if opts.Output == outputJSON {
		return writeJSON(out, items)
	}
	return writeListTable(out, items, time.Now())
}

func writeListTable(out io.Writer, items []experimentalv1.Experiment, now time.Time) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(w, "NAME\tPHASE\tENABLED\tTRAFFIC\tPODS\tTTL\tAGE\n")
	for i := range items {
		exp := &items[i]
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			exp.Name,
			orDash(string(exp.Status.Phase)),
			yesNo(isEnabled(exp)),
			trafficDescription(exp),
			orDash(exp.Status.PodsReady),
			orDash(stringValue(exp.Spec.TTL)),
			humanAge(now.Sub(exp.CreationTimestamp.Time)),
		)
	}
	return w.Flush()
}

func trafficDescription(exp *experimentalv1.Experiment) string {
	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit && exp.Spec.TrafficPercent != nil {
		return fmt.Sprintf("split(%d%%)", *exp.Spec.TrafficPercent)
	}
	return orDash(string(exp.Spec.Traffic))
}

func sortByName(items []experimentalv1.Experiment) {
	slices.SortFunc(items, func(a, b experimentalv1.Experiment) int {
		return strings.Compare(a.Name, b.Name)
	})
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
