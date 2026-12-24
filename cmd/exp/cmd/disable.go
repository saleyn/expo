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
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// DisableOptions holds options for the disable command
type DisableOptions struct {
	Namespace string
	Force     bool
}

// NewDisableCmd creates the disable command
func NewDisableCmd() *cobra.Command {
	opts := &DisableOptions{
		Namespace: defaultNamespace,
	}

	cmd := &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable and clean up an experiment",
		Long: `Disable an experiment and let the controller remove its resources.

Disabling an experiment sets spec.enabled to false. The controller then stops
traffic routing and removes the pods, services and ingresses it created. The
Experiment resource itself is kept, so it can be reviewed.

Example:
  expo disable experiment-dyn-checkout-v2
  expo disable experiment-dyn-payment-retry -n production
  expo disable experiment-dyn-auth-upgrade --force`,
		Aliases: []string{"stop", "cleanup"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			return runDisable(context.Background(), c, args[0], opts, os.Stdin, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&opts.Namespace, "namespace", "n", opts.Namespace, "Kubernetes namespace")
	cmd.Flags().BoolVarP(&opts.Force, "force", "f", opts.Force, "Force disable without confirmation")

	return cmd
}

func runDisable(
	ctx context.Context, c client.Client, name string, opts *DisableOptions, in io.Reader, out io.Writer,
) error {
	if !opts.Force {
		_, _ = fmt.Fprintf(out, "This will disable experiment %s in namespace %s.\n", name, opts.Namespace)
		_, _ = fmt.Fprintf(out, "The controller will remove its pods, services and ingresses.\n")
		_, _ = fmt.Fprintf(out, "Continue? (yes/no): ")

		line, _ := bufio.NewReader(in).ReadString('\n')
		if response := strings.TrimSpace(line); response != "yes" && response != "y" {
			_, _ = fmt.Fprintln(out, "Cancelled")
			return nil
		}
	}

	key := client.ObjectKey{Namespace: opts.Namespace, Name: name}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		exp := &experimentalv1.Experiment{}
		if err := c.Get(ctx, key, exp); err != nil {
			return err
		}
		enabled := false
		exp.Spec.Enabled = &enabled
		return c.Update(ctx, exp)
	})
	if err != nil {
		return fmt.Errorf("failed to disable experiment %s in %s: %w", name, opts.Namespace, err)
	}

	_, _ = fmt.Fprintf(out,
		"✓ Experiment %s disabled; the controller will clean up its resources\n", name)
	_, _ = fmt.Fprintf(out, "View status: expo get %s -n %s\n", name, opts.Namespace)
	return nil
}
