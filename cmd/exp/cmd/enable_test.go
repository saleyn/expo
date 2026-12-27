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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// stoppedBy returns a change that stops an experiment for cause.
func stoppedBy(cause experimentalv1.StopCause) func(*experimentalv1.Experiment) {
	return func(e *experimentalv1.Experiment) {
		switch cause {
		case experimentalv1.StopDisabled:
			e.Spec.Enabled = new(false)
		case experimentalv1.StopTTL:
			e.Spec.TTL = new("1h") // The experiment is two days old.
		case experimentalv1.StopMerge, experimentalv1.StopBranchDelete:
			e.RecordAutoDisabled(cause, time.Now())
		}
	}
}

func TestRunEnable(t *testing.T) {
	const started = "will create its resources"
	for _, tc := range []struct {
		cause   experimentalv1.StopCause
		output  string
		wantErr string
	}{
		{"", "already enabled", ""},
		{experimentalv1.StopDisabled, started, ""},
		{experimentalv1.StopMerge, started, ""},
		{experimentalv1.StopBranchDelete, started, ""},
		{experimentalv1.StopTTL, "", "raise ttl"},
	} {
		c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, stoppedBy(tc.cause)))
		var out bytes.Buffer
		err := runEnable(context.Background(), c, cliExpName, defaultNamespace, &out)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: error = %v, want %q", tc.cause, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !strings.Contains(out.String(), tc.output) {
			t.Errorf("%q: output %q, error %v; want %q", tc.cause, out.String(), err, tc.output)
		}
		if !isEnabled(getTestExperiment(t, c)) {
			t.Errorf("%q: the experiment is still stopped", tc.cause)
		}
	}
}

// TestApplyWarnsAboutAStoppedExperiment checks that apply neither restarts an
// experiment that Expo stopped nor hides that it stays stopped.
func TestApplyWarnsAboutAStoppedExperiment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "experiment.yaml")
	for cause, want := range map[experimentalv1.StopCause]string{
		"":                              "",
		experimentalv1.StopMerge:        "expo enable " + cliExpName,
		experimentalv1.StopBranchDelete: "was deleted",
		experimentalv1.StopTTL:          "raise ttl",
	} {
		exp := cliExperiment(cliExpName, defaultNamespace, stoppedBy(cause))
		content := "branch: " + exp.Spec.Branch + "\nenabled: true\n" +
			"name: " + strings.TrimPrefix(cliExpName, "experiment-dyn-") + "\n"
		if exp.Spec.TTL != nil {
			content += "ttl: " + *exp.Spec.TTL + "\n"
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c := fakeCLIClient(t, exp)
		var out bytes.Buffer
		err := runApplyWith(context.Background(), &ApplyOptions{File: file, Namespace: defaultNamespace}, &out, nil,
			func() (client.Client, error) { return c, nil })
		if err != nil {
			t.Fatal(err)
		}
		warned := strings.Contains(out.String(), "warning:")
		if warned != (want != "") || !strings.Contains(out.String(), want) {
			t.Errorf("%q: output %q, want %q in a warning", cause, out.String(), want)
		}
		if got := getTestExperiment(t, c).StopCause(time.Now()); got != cause {
			t.Errorf("after apply the stop cause is %q, want %q", got, cause)
		}
	}
}

func TestListShowsAStoppedExperimentAsNotEnabled(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, stoppedBy(experimentalv1.StopMerge)))
	var out bytes.Buffer
	opts := &ListOptions{Namespace: defaultNamespace, Output: outputTable}
	if err := runList(context.Background(), c, opts, &out); err != nil {
		t.Fatal(err)
	}
	if fields := strings.Fields(strings.Split(out.String(), "\n")[1]); fields[2] != "no" {
		t.Errorf("row = %v, want ENABLED no", fields)
	}
}
