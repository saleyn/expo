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
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// flagMode is the --mode flag the set-traffic command takes.
const flagMode = "--mode"

func TestRunListJSONAndUTC(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, cliNamespaceOther, nil))
	var buf bytes.Buffer
	opts := &ListOptions{Namespace: cliNamespaceOther, Output: outputJSON, UTC: true}
	if err := runList(context.Background(), c, opts, &buf); err != nil {
		t.Fatalf("runList() json: %v", err)
	}
	if !strings.Contains(buf.String(), cliExpName) {
		t.Errorf("json output lacks %s:\n%s", cliExpName, buf.String())
	}
	buf.Reset()
	opts.Output = outputTable
	if err := runList(context.Background(), c, opts, &buf); err != nil {
		t.Fatalf("runList() table in UTC: %v", err)
	}
}

func TestRunListRejectsBadSortAndOutput(t *testing.T) {
	c := fakeCLIClient(t)
	var buf bytes.Buffer
	opts := &ListOptions{Namespace: cliNamespaceOther, Output: outputTable, Sort: "nosuchcolumn"}
	if err := runList(context.Background(), c, opts, &buf); err == nil {
		t.Error("runList() accepted an unknown sort column")
	}
	opts = &ListOptions{Namespace: cliNamespaceOther, Output: outputYAML}
	if err := runList(context.Background(), c, opts, &buf); err == nil {
		t.Error("runList() accepted an unknown output format")
	}
}

func TestRunListReportsListFailure(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(mustScheme(t)).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("api unavailable")
		},
	}).Build()
	var buf bytes.Buffer
	err := runList(context.Background(), c, &ListOptions{Namespace: cliNamespaceOther, Output: outputTable}, &buf)
	if err == nil || !strings.Contains(err.Error(), "failed to list experiments") {
		t.Fatalf("runList() = %v, want a list failure", err)
	}
}

func mustScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s, err := experimentScheme()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The command wiring: each command's RunE reads the kubeconfig, then runs.

func TestCommandsRequireKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		cmd  *cobra.Command
		args []string
	}{
		{NewListCmd(), []string{"-n", cliNamespaceOther}},
		{NewGetCmd(), []string{cliExpName, "-n", cliNamespaceOther}},
		{NewDisableCmd(), []string{cliExpName, "-n", cliNamespaceOther}},
		{NewEnableCmd(), []string{cliExpName, "-n", cliNamespaceOther}},
		{NewSetTrafficCmd(), []string{
			cliExpName, "-n", cliNamespaceOther, flagMode, trafficNone,
		}},
	}
	for _, tc := range cases {
		tc.cmd.SetArgs(tc.args)
		tc.cmd.SetOut(&bytes.Buffer{})
		tc.cmd.SetErr(&bytes.Buffer{})
		if err := tc.cmd.Execute(); err == nil {
			t.Errorf("%s: no error without a kubeconfig", tc.cmd.Name())
		}
	}
}

func TestSetTrafficCommandRejectsBadFlagsBeforeConnecting(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	cmd := NewSetTrafficCmd()
	cmd.SetArgs([]string{cliExpName, flagMode, "bogus"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || strings.Contains(err.Error(), "kubeconfig") {
		t.Fatalf("set-traffic with a bad mode = %v, want a flag error before any connection", err)
	}
}

func TestCommandsReportMissingExperiment(t *testing.T) {
	// The stub answers 404 for every Experiment, so each command fails at
	// its lookup, after it has connected.
	s := newStubAPIServer(t, http.StatusCreated)
	useKubeconfig(t, s.URL)
	cases := []struct {
		cmd  *cobra.Command
		args []string
	}{
		{NewGetCmd(), []string{cliExpName, "-n", cliNamespaceOther}},
		{NewDisableCmd(), []string{cliExpName, "-n", cliNamespaceOther, "--force"}},
		{NewEnableCmd(), []string{cliExpName, "-n", cliNamespaceOther}},
		{NewSetTrafficCmd(), []string{
			cliExpName, "-n", cliNamespaceOther, flagMode, trafficNone,
		}},
	}
	for _, tc := range cases {
		tc.cmd.SetArgs(tc.args)
		tc.cmd.SetOut(&bytes.Buffer{})
		tc.cmd.SetErr(&bytes.Buffer{})
		if err := tc.cmd.Execute(); err == nil {
			t.Errorf("%s: no error for a missing experiment", tc.cmd.Name())
		}
	}

}
