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
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"
	sigsyaml "sigs.k8s.io/yaml"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// GetOptions holds options for the get command
type GetOptions struct {
	Namespace string
	Output    string
}

// NewGetCmd creates the get command
func NewGetCmd() *cobra.Command {
	opts := &GetOptions{
		Namespace: defaultNamespace,
		Output:    "yaml",
	}

	cmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Get experiment details",
		Long: `Display the full resource for an experiment, including its status.

Example:
  expo get experiment-dyn-checkout-v2
  expo get experiment-dyn-payment-retry -n production
  expo get experiment-dyn-auth-upgrade -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			return runGet(context.Background(), c, args[0], opts, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVarP(&opts.Output, "output", "o", opts.Output, "Output format (yaml or json)")

	return cmd
}

func runGet(ctx context.Context, c client.Client, name string, opts *GetOptions, out io.Writer) error {
	if opts.Output != outputYAML && opts.Output != outputJSON {
		return fmt.Errorf("unknown output format: %s", opts.Output)
	}

	exp := &experimentalv1.Experiment{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: opts.Namespace, Name: name}, exp); err != nil {
		return fmt.Errorf("failed to get experiment %s in %s: %w", name, opts.Namespace, err)
	}
	// Typed objects from the client have no TypeMeta and noisy field ownership; add the
	// type so the output can be applied back with kubectl.
	exp.APIVersion = experimentalv1.SchemeGroupVersion.String()
	exp.Kind = "Experiment"
	exp.ManagedFields = nil

	if opts.Output == outputJSON {
		return writeJSON(out, exp)
	}
	data, err := sigsyaml.Marshal(exp)
	if err != nil {
		return fmt.Errorf("failed to encode YAML: %w", err)
	}
	_, err = out.Write(data)
	return err
}
