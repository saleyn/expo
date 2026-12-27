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
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// NewEnableCmd creates the enable command.
func NewEnableCmd() *cobra.Command {
	namespace := defaultNamespace

	cmd := &cobra.Command{
		Use:   "enable <name>",
		Short: "Start a disabled experiment again",
		Long: `Start an experiment again that was disabled with expo disable, or that Expo
stopped because its branch was merged or deleted.

An experiment whose TTL has ended starts again when its ttl is raised, not with
this command. The TTL counts from the creation of the experiment.

Example:
  expo enable experiment-dyn-checkout-v2
  expo enable experiment-dyn-payment-retry -n production`,
		Aliases: []string{"start"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			return runEnable(context.Background(), c, args[0], namespace, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVarP(&namespace, "namespace", "n", namespace, "Kubernetes namespace")
	return cmd
}

func runEnable(ctx context.Context, c client.Client, name, namespace string, out io.Writer) error {
	key := client.ObjectKey{Namespace: namespace, Name: name}
	running := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		exp := &experimentalv1.Experiment{}
		if err := c.Get(ctx, key, exp); err != nil {
			return err
		}
		now := time.Now()
		if exp.TTLExpired(now) {
			return fmt.Errorf("its ttl of %s has ended; %s", *exp.Spec.TTL, raiseTTL)
		}
		if running = exp.StopCause(now) == ""; running {
			return nil
		}
		// The stop by a merge or deletion is in the status, which users
		// cannot write, so the restart is an annotation that outranks
		// it.
		exp.Restart(now)
		return c.Update(ctx, exp)
	})
	if err != nil {
		return fmt.Errorf("failed to enable experiment %s in %s: %w", name, namespace, err)
	}
	if running {
		_, _ = fmt.Fprintf(out, "Experiment %s is already enabled\n", name)
		return nil
	}
	_, _ = fmt.Fprintf(out, "✓ Experiment %s enabled; the controller will create its resources\n", name)
	_, _ = fmt.Fprintf(out, "View status: expo get %s -n %s\n", name, namespace)
	return nil
}

// raiseTTL tells how to run an experiment whose TTL has ended.
const raiseTTL = "raise ttl, which counts from the creation, or delete the experiment and apply it again"

// restartHint says why Expo keeps exp stopped although its spec enables it, and
// how to start it, or "" when it runs or the spec itself disables it.
func restartHint(exp *experimentalv1.Experiment) string {
	switch exp.StopCause(time.Now()) {
	case experimentalv1.StopTTL:
		return fmt.Sprintf("stays disabled: its ttl of %s has ended; %s", *exp.Spec.TTL, raiseTTL)
	case experimentalv1.StopMerge, experimentalv1.StopBranchDelete:
		return fmt.Sprintf("stays disabled: %s; to run it again: expo enable %s -n %s",
			exp.Status.AutoDisabled.Message(), exp.Name, exp.Namespace)
	}
	return ""
}
