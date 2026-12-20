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

// GetOptions holds options for the get command
type GetOptions struct {
	Namespace string
	Output    string
}

// NewGetCmd creates the get command
func NewGetCmd() *cobra.Command {
	opts := &GetOptions{
		Namespace: "default",
		Output:    "yaml",
	}

	cmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Get experiment details",
		Long: `Display detailed information about an experiment.

Shows full status including phase, conditions, traffic serving, and pod readiness.

Example:
  exp get checkout-v2
  exp get payment-retry -n production
  exp get auth-upgrade -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGet(cmd.Context(), args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVarP(&opts.Output, "output", "o", opts.Output, "Output format (yaml or json)")

	return cmd
}

func runGet(ctx context.Context, name string, opts *GetOptions) error {
	// In a real implementation, this would fetch the experiment from Kubernetes
	fmt.Printf("Getting experiment: %s\n", name)
	fmt.Printf("Namespace: %s\n\n", opts.Namespace)

	switch opts.Output {
	case "yaml":
		fmt.Println(`apiVersion: expo.k8s.io/v1
kind: Experiment
metadata:
  name: checkout-v2
  namespace: default
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  replicas: 2
  traffic: none
  ttl: 7d
  enabled: true
status:
  phase: Running
  podsReady: 2/2
  trafficServing: 0%
  observedGeneration: 1
  conditions:
  - type: Reconciling
    status: "False"
    reason: Complete
    message: Experiment reconciliation complete
  - type: ConfigValid
    status: "True"
    reason: ConfigReady
    message: Configuration is valid
  - type: TrafficRouted
    status: "True"
    reason: TrafficReady
    message: 'Traffic routing configured for mode: none'`)

	case "json":
		fmt.Println(`{
  "apiVersion": "expo.k8s.io/v1",
  "kind": "Experiment",
  "metadata": {
    "name": "checkout-v2",
    "namespace": "default"
  },
  "spec": {
    "branch": "feature/checkout-v2",
    "workloadType": "Deployment",
    "replicas": 2,
    "traffic": "none",
    "ttl": "7d",
    "enabled": true
  },
  "status": {
    "phase": "Running",
    "podsReady": "2/2",
    "trafficServing": "0%",
    "observedGeneration": 1
  }
}`)

	default:
		return fmt.Errorf("unknown output format: %s", opts.Output)
	}

	return nil
}
