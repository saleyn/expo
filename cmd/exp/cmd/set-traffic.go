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
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// SetTrafficOptions holds options for the set-traffic command
type SetTrafficOptions struct {
	Namespace string
	Mode      string
	Percent   int32
	// KeepPercent leaves the stored weight of an experiment that is already in
	// split mode unchanged; the command sets it when --percent is not given.
	KeepPercent bool
}

// NewSetTrafficCmd creates the set-traffic command
func NewSetTrafficCmd() *cobra.Command {
	opts := &SetTrafficOptions{
		Namespace: defaultNamespace,
		Mode:      trafficSplit,
		Percent:   experimentalv1.DefaultTrafficPercent,
	}

	cmd := &cobra.Command{
		Use:   "set-traffic <name>",
		Short: "Adjust traffic for an experiment",
		Long: `Change traffic routing mode and percentage for an experiment.

Traffic modes:
  none   - No user traffic (0%)
  split  - Weighted canary routing with custom percentage (needs spec.host)
  all    - Shared production pool

Example:
  expo set-traffic experiment-dyn-checkout-v2 --mode split --percent 25
  expo set-traffic experiment-dyn-payment-retry --mode none
  expo set-traffic experiment-dyn-auth-upgrade --mode all`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateTrafficFlags(opts); err != nil {
				return err
			}
			opts.KeepPercent = !cmd.Flags().Changed("percent")
			c, err := newClient()
			if err != nil {
				return err
			}
			return runSetTraffic(context.Background(), c, args[0], opts, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().StringVar(&opts.Mode, "mode", opts.Mode, "Traffic mode (none, split, or all)")
	cmd.Flags().Int32Var(&opts.Percent, "percent", opts.Percent,
		"Traffic percentage for split mode (0-100); without it, an experiment already in split mode keeps its weight")

	return cmd
}

func validateTrafficFlags(opts *SetTrafficOptions) error {
	switch opts.Mode {
	case trafficNone, trafficSplit, trafficAll:
	default:
		return fmt.Errorf("invalid traffic mode: %s (must be none, split, or all)", opts.Mode)
	}
	if opts.Percent < 0 || opts.Percent > 100 {
		return fmt.Errorf("traffic percent must be between 0 and 100, got %d", opts.Percent)
	}
	return nil
}

func runSetTraffic(ctx context.Context, c client.Client, name string, opts *SetTrafficOptions, out io.Writer) error {
	if err := validateTrafficFlags(opts); err != nil {
		return err
	}

	key := client.ObjectKey{Namespace: opts.Namespace, Name: name}
	percent := opts.Percent
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		exp := &experimentalv1.Experiment{}
		if err := c.Get(ctx, key, exp); err != nil {
			return err
		}

		if opts.Mode == trafficSplit {
			// The canary Ingress is built from spec.host, so split traffic cannot be set without it.
			if stringValue(exp.Spec.Host) == "" {
				return fmt.Errorf("experiment %s has no spec.host; split traffic needs a canary host", name)
			}
			percent = opts.Percent
			alreadySplit := exp.Spec.Traffic == experimentalv1.TrafficModeSplit && exp.Spec.TrafficPercent != nil
			if opts.KeepPercent && alreadySplit {
				percent = *exp.Spec.TrafficPercent
			}
			exp.Spec.TrafficPercent = &percent
		}
		exp.Spec.Traffic = experimentalv1.TrafficMode(opts.Mode)
		return c.Update(ctx, exp)
	})
	if err != nil {
		return fmt.Errorf("failed to set traffic for experiment %s in %s: %w", name, opts.Namespace, err)
	}

	_, _ = fmt.Fprintf(out, "✓ Traffic for experiment %s set to %s", name, opts.Mode)
	if opts.Mode == trafficSplit {
		_, _ = fmt.Fprintf(out, " (%d%%)", percent)
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintf(out, "View status: expo get %s -n %s\n", name, opts.Namespace)
	return nil
}
