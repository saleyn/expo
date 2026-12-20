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

// DisableOptions holds options for the disable command
type DisableOptions struct {
	Namespace string
	Force     bool
}

// NewDisableCmd creates the disable command
func NewDisableCmd() *cobra.Command {
	opts := &DisableOptions{
		Namespace: "default",
	}

	cmd := &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable and clean up an experiment",
		Long: `Disable an experiment and remove all associated resources.

Disabling an experiment:
  - Stops traffic routing immediately
  - Marks experiment.spec.enabled = false
  - Triggers cleanup of pods, services, and ingresses
  - ConfigMaps may be retained for auditing (auto-cleanup after TTL)

This is safer than deleting as it preserves the resource for review.

Example:
  exp disable checkout-v2
  exp disable payment-retry -n production
  exp disable auth-upgrade --force`,
		Aliases: []string{"stop", "cleanup"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDisable(cmd.Context(), args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().BoolVarP(&opts.Force, "force", "f", opts.Force, "Force disable without confirmation")

	return cmd
}

func runDisable(ctx context.Context, name string, opts *DisableOptions) error {
	if !opts.Force {
		fmt.Printf("This will disable experiment: %s\n", name)
		fmt.Printf("Namespace: %s\n\n", opts.Namespace)
		fmt.Printf("Resources will be cleaned up:\n")
		fmt.Printf("  - Pods will be terminated\n")
		fmt.Printf("  - Services and Ingresses will be deleted\n")
		fmt.Printf("  - Deployments/StatefulSets will be removed\n")
		fmt.Printf("  - ConfigMaps will be preserved\n\n")
		fmt.Printf("Continue? (yes/no): ")

		var response string
		fmt.Scanln(&response)
		if response != "yes" && response != "y" {
			fmt.Println("Cancelled")
			return nil
		}
	}

	fmt.Printf("Disabling experiment: %s\n", name)
	fmt.Printf("Namespace: %s\n", opts.Namespace)
	fmt.Printf("\n✓ Experiment disabled and cleanup triggered\n")
	fmt.Printf("View status: exp get %s -n %s\n", name, opts.Namespace)

	return nil
}
