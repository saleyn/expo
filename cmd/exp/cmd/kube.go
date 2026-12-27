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
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func init() {
	// The CLI prints its own output. Without a logger, controller-runtime prints a warning with
	// a stack trace on first use, so discard its logs.
	ctrllog.SetLogger(logr.Discard())
}

// newClient returns a client for the Experiment resources in the kubeconfig in use
// (KUBECONFIG, or the in-cluster configuration).
func newClient() (client.Client, error) {
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load kubeconfig: %w", err)
	}
	scheme, err := experimentScheme()
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes client: %w", err)
	}
	return c, nil
}

// experimentScheme returns a scheme that knows the Experiment types.
func experimentScheme() (*runtime.Scheme, error) {
	scheme := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("failed to register experiment types: %w", err)
	}
	return scheme, nil
}

// writeJSON writes v as indented JSON followed by a newline.
func writeJSON(out io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode JSON: %w", err)
	}
	_, err = fmt.Fprintln(out, string(data))
	return err
}

// humanAge formats an age as the largest whole unit: 3d, 5h, 12m or 40s.
func humanAge(age time.Duration) string {
	switch {
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(age.Hours())/24)
	case age >= time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	case age >= time.Minute:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(age.Seconds()))
	}
}

// isEnabled reports whether nothing stops an experiment, as the controller
// decides it. spec.enabled alone does not tell: it stays true when the TTL ends
// or the branch is merged or deleted.
func isEnabled(exp *experimentalv1.Experiment) bool {
	return exp.StopCause(time.Now()) == ""
}
