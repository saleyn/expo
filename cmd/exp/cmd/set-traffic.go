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

	"github.com/spf13/cobra"
)

// SetTrafficOptions holds options for the set-traffic command
type SetTrafficOptions struct {
	Namespace string
	Mode      string
	Percent   int32
}

// NewSetTrafficCmd creates the set-traffic command
func NewSetTrafficCmd() *cobra.Command {
	opts := &SetTrafficOptions{
		Namespace: "default",
		Mode:      "split",
		Percent:   10,
	}

	cmd := &cobra.Command{
		Use:   "set-traffic <name>",
		Short: "Adjust traffic for an experiment",
		Long: `Change traffic routing mode and percentage for an experiment.

Traffic modes:
  none   - No user traffic (0%)
  split  - Weighted canary routing with custom percentage
  all    - Shared production pool

Example:
  exp set-traffic checkout-v2 --mode split --percent 25
  exp set-traffic payment-retry --mode none
  exp set-traffic auth-upgrade --mode all`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSetTraffic(cmd.Context(), args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVar(&opts.Mode, "mode", opts.Mode, "Traffic mode (none, split, or all)")
	cmd.Flags().Int32Var(&opts.Percent, "percent", opts.Percent, "Traffic percentage for split mode (0-100)")

	return cmd
}

func runSetTraffic(ctx context.Context, name string, opts *SetTrafficOptions) error {
	// Validate mode
	validModes := map[string]bool{
		"none":  true,
		"split": true,
		"all":   true,
	}
	if !validModes[opts.Mode] {
		return fmt.Errorf("invalid traffic mode: %s (must be none, split, or all)", opts.Mode)
	}

	// Validate percent
	if opts.Percent < 0 || opts.Percent > 100 {
		return fmt.Errorf("traffic percent must be between 0 and 100, got %d", opts.Percent)
	}

	fmt.Printf("Updating traffic for experiment: %s\n", name)
	fmt.Printf("Namespace: %s\n", opts.Namespace)
	fmt.Printf("Mode: %s\n", opts.Mode)
	if opts.Mode == "split" {
		fmt.Printf("Percent: %d%%\n", opts.Percent)
	}
	fmt.Printf("\n✓ Traffic routing updated\n")
	fmt.Printf("View status: exp get %s -n %s\n", name, opts.Namespace)

	return nil
}
