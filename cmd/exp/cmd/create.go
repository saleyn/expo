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
	"strings"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// CreateOptions holds options for the create command
type CreateOptions struct {
	Namespace      string
	Workload       string
	Replicas       int32
	Traffic        string
	TrafficPercent int32
	Host           string
	TTL            string
	Enabled        bool
	DryRun         bool
	Config         map[string]string
}

// NewCreateCmd creates the create command
func NewCreateCmd() *cobra.Command {
	opts := &CreateOptions{
		Namespace:      defaultNamespace,
		Workload:       defaultWorkloadType,
		Replicas:       1,
		Traffic:        trafficNone,
		TrafficPercent: 10,
		Enabled:        true,
		Config:         make(map[string]string),
	}

	cmd := &cobra.Command{
		Use:   "create <branch>",
		Short: "Create a new experiment",
		Long: `Create a new experiment for testing a feature branch.

Example:
  exp create feature/checkout-v2
  exp create feature/payment-retry -r 2 --traffic split --percent 10`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCreate(args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVarP(&opts.Workload, "workload", "w", opts.Workload, "Workload type (Deployment or StatefulSet)")
	cmd.Flags().Int32VarP(&opts.Replicas, "replicas", "r", opts.Replicas, "Number of pod replicas")
	cmd.Flags().StringVar(&opts.Traffic, "traffic", opts.Traffic, "Traffic mode (none, split, or all)")
	cmd.Flags().Int32Var(&opts.TrafficPercent, "percent", opts.TrafficPercent, "Traffic percentage for split mode (0-100)")
	cmd.Flags().StringVar(&opts.Host, "host", opts.Host, "Hostname for canary ingress (required for split mode)")
	cmd.Flags().StringVar(&opts.TTL, "ttl", opts.TTL, "Time-to-live for experiment (e.g., 7d, 48h)")
	cmd.Flags().BoolVar(&opts.Enabled, "enabled", opts.Enabled, "Whether the experiment starts enabled")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", opts.DryRun, "Validate the experiment and print it without creating it")

	return cmd
}

func runCreate(branch string, opts *CreateOptions) error {
	// Get Kubernetes client
	clientset, err := getKubernetesClient()
	if err != nil {
		return fmt.Errorf("failed to get kubernetes client: %w", err)
	}

	// Generate experiment name from branch
	expName := branchToExperimentName(branch)

	// Create Experiment resource
	var trafficMode experimentalv1.TrafficMode
	switch opts.Traffic {
	case trafficNone:
		trafficMode = experimentalv1.TrafficModeNone
	case trafficSplit:
		trafficMode = experimentalv1.TrafficModeSplit
	case "all":
		trafficMode = experimentalv1.TrafficModeAll
	default:
		return fmt.Errorf("invalid traffic mode: %s", opts.Traffic)
	}

	var workloadType experimentalv1.WorkloadType
	switch opts.Workload {
	case "Deployment":
		workloadType = experimentalv1.WorkloadTypeDeployment
	case "StatefulSet":
		workloadType = experimentalv1.WorkloadTypeStatefulSet
	default:
		return fmt.Errorf("invalid workload type: %s", opts.Workload)
	}

	enabled := opts.Enabled
	exp := &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      expName,
			Namespace: opts.Namespace,
		},
		Spec: experimentalv1.ExperimentSpec{
			Branch:       branch,
			WorkloadType: workloadType,
			Replicas:     &opts.Replicas,
			Traffic:      trafficMode,
			Enabled:      &enabled,
			Config:       opts.Config,
		},
	}

	// Add traffic-specific fields
	if opts.Traffic == trafficSplit {
		if opts.Host == "" {
			return fmt.Errorf("--host is required for split traffic mode")
		}
		exp.Spec.Host = &opts.Host
		exp.Spec.TrafficPercent = &opts.TrafficPercent
	}

	// Add TTL if specified
	if opts.TTL != "" {
		exp.Spec.TTL = &opts.TTL
	}

	// --dry-run is syntactic sugar for `exp lint`: validate the assembled
	// experiment client-side and report without touching the cluster.
	if opts.DryRun {
		issues := validateExperiment(exp)
		if errs := errorIssues(issues); len(errs) > 0 {
			fmt.Printf("✗ Experiment %s is invalid:\n", expName)
			for _, issue := range issues {
				fmt.Printf("    %s\n", issue)
			}
			return fmt.Errorf("dry-run failed: %d issue(s)", len(errs))
		}
		for _, issue := range issues {
			fmt.Printf("    %s\n", issue)
		}
		fmt.Printf("✓ Experiment %s is valid (dry-run, not created)\n", expName)
		return nil
	}

	// Create the experiment (would need actual client implementation)
	// For now, just show what would be created
	fmt.Printf("Creating experiment: %s\n", expName)
	fmt.Printf("  Branch: %s\n", branch)
	fmt.Printf("  Namespace: %s\n", opts.Namespace)
	fmt.Printf("  Workload: %s (%d replicas)\n", opts.Workload, opts.Replicas)
	fmt.Printf("  Traffic: %s", opts.Traffic)
	if opts.Traffic == trafficSplit {
		fmt.Printf(" (%d%% to %s)", opts.TrafficPercent, opts.Host)
	}
	fmt.Printf("\n")
	if opts.TTL != "" {
		fmt.Printf("  TTL: %s\n", opts.TTL)
	}

	_ = clientset
	_ = exp

	fmt.Printf("\n✓ Experiment would be created\n")
	fmt.Printf("View status: exp get %s -n %s\n", expName, opts.Namespace)

	return nil
}

// branchToExperimentName converts a branch name to a dynamic experiment name,
// which must carry the experiment-dyn- prefix the webhook and lint enforce:
// feature/checkout-v2 -> experiment-dyn-checkout-v2
func branchToExperimentName(branch string) string {
	name := strings.TrimPrefix(branch, "feature/")
	name = strings.ReplaceAll(name, "/", "-")
	return "experiment-dyn-" + name
}

// getKubernetesClient returns a Kubernetes client
func getKubernetesClient() (*kubernetes.Clientset, error) {
	// This would load kubeconfig and return a client
	// For now, return nil as placeholder
	return nil, nil
}
