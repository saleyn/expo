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
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// TestCreateRefusesBadOptions runs the create command itself. Every case fails
// before a cluster client is needed.
func TestCreateRefusesBadOptions(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"removed traffic mode", []string{"--traffic", "all"}, "invalid traffic mode: all"},
		{"unknown workload", []string{"--workload", "DaemonSet"}, "invalid workload type: DaemonSet"},
		{"split without host", []string{"--traffic", trafficSplit}, "--host is required for split traffic mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := NewCreateCmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append([]string{testCheckoutBranch, dryRunFlag}, tt.args...))
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCreateDryRunAcceptsStatefulSet(t *testing.T) {
	cmd := NewCreateCmd()
	cmd.SetArgs([]string{testCheckoutBranch, dryRunFlag, "--workload", "StatefulSet"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("a valid StatefulSet experiment was refused: %v", err)
	}
}

// TestApplyReportsAPIErrors checks that a failed API call names the experiment,
// keeps the cause, and is not reported as applied.
func TestApplyReportsAPIErrors(t *testing.T) {
	refused := errors.New("the API server refused")
	path := writeApplyFile(t, "name: checkout-v2\nbranch: feature/checkout-v2\n")
	apply := func(c client.Client) (string, error) {
		var out bytes.Buffer
		err := runApplyWith(context.Background(), &ApplyOptions{File: path, Namespace: "shop"}, &out, nil,
			func() (client.Client, error) { return c, nil })
		return out.String(), err
	}

	tests := []struct {
		name   string
		exists bool
		funcs  interceptor.Funcs
		want   string
	}{
		{"get", false, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return refused
			}}, "failed to get experiment experiment-dyn-checkout-v2 in shop"},
		{"create", false, interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return refused
			}}, "failed to create experiment experiment-dyn-checkout-v2 in shop"},
		{"update", true, interceptor.Funcs{
			Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				return refused
			}}, "failed to update experiment experiment-dyn-checkout-v2 in shop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, ok := newFakeClient(t).(client.WithWatch)
			if !ok {
				t.Fatal("the fake client does not support watches")
			}
			if tt.exists {
				if _, err := apply(base); err != nil {
					t.Fatalf("first apply failed: %v", err)
				}
			}
			out, err := apply(interceptor.NewClient(base, tt.funcs))
			if !errors.Is(err, refused) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q with its cause", err, tt.want)
			}
			if strings.Contains(out, "experiment/") {
				t.Errorf("a failed apply was reported as done: %q", out)
			}
		})
	}
}
