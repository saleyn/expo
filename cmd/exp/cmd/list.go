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
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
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

Shows experiment name, status, traffic mode, TTL remaining, and pod readiness.

Example:
  exp list
  exp list -n production
  exp list -o json`,
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVarP(&opts.Output, "output", "o", opts.Output, "Output format (table or json)")

	return cmd
}

func runList(opts *ListOptions) error {
	// In a real implementation, this would query the Kubernetes API
	// For now, show a template of what the output would look like

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	switch opts.Output {
	case "table":
		return listTable(w, opts.Namespace)
	case "json":
		return listJSON(opts.Namespace)
	default:
		return fmt.Errorf("unknown output format: %s", opts.Output)
	}
}

func listTable(w io.Writer, namespace string) error {
	_, _ = fmt.Fprintf(w, "NAME\tSTATUS\tTRAFFIC\tPODS\tTTL\tAGE\n")
	_, _ = fmt.Fprintf(w, "----\t------\t-------\t----\t---\t---\n")

	// Example output (would be replaced with real data)
	_, _ = fmt.Fprintf(w, "checkout-v2\tRunning\tnone\t2/2\t5d\t2d\n")
	_, _ = fmt.Fprintf(w, "payment-retry\tRunning\tsplit(10%%)\t3/3\t10d\t5d\n")
	_, _ = fmt.Fprintf(w, "auth-upgrade\tRunning\tall\t1/1\t3d\t1d\n")

	return nil
}

func listJSON(namespace string) error {
	// In real implementation, output actual JSON
	fmt.Println(`[
  {
    "name": "checkout-v2",
    "namespace": "default",
    "status": "Running",
    "traffic": "none",
    "podsReady": "2/2",
    "ttl": "5d",
    "age": "2d"
  },
  {
    "name": "payment-retry",
    "namespace": "default",
    "status": "Running",
    "traffic": "split",
    "trafficPercent": 10,
    "podsReady": "3/3",
    "ttl": "10d",
    "age": "5d"
  }
]`)
	return nil
}
