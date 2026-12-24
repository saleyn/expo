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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// Names and hosts shared by the apply tests.
const (
	applyShortName     = "checkout-v2"
	applyTestHost      = "api.example.com"
	applyTestNamespace = "staging"
)

func TestParseApplyFileAcceptsShortFile(t *testing.T) {
	file, err := ParseApplyFile([]byte("branch: feature/checkout-v2\ntraffic: none\nttl: 7d\n"))
	if err != nil {
		t.Fatalf("ParseApplyFile() error: %v", err)
	}
	if file.Branch != "feature/checkout-v2" || file.Traffic != experimentalv1.TrafficModeNone {
		t.Errorf("unexpected parse result: %+v", file)
	}
	if file.TTL == nil || *file.TTL != "7d" {
		t.Errorf("TTL not parsed: %+v", file.TTL)
	}
}

func TestParseApplyFileRejectsStaleKeys(t *testing.T) {
	cases := map[string]string{
		"apiVersion": "apiVersion: expo.aleynikov.org/v1\nbranch: feature/x\n",
		"kind":       "kind: Experiment\nbranch: feature/x\n",
	}
	for key, data := range cases {
		t.Run(key, func(t *testing.T) {
			if _, err := ParseApplyFile([]byte(data)); err == nil {
				t.Errorf("expected an error for %s", key)
			}
		})
	}
}

func TestBuildExperimentDefaults(t *testing.T) {
	file, err := ParseApplyFile([]byte("branch: feature/checkout-v2\n"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := BuildExperiment(file, "production")
	if err != nil {
		t.Fatalf("BuildExperiment() error: %v", err)
	}
	if exp.APIVersion != apiVersionExpo || exp.Kind != kindExperiment {
		t.Errorf("TypeMeta = %s/%s, want %s/%s", exp.APIVersion, exp.Kind, apiVersionExpo, kindExperiment)
	}
	if exp.Name != cliExpName {
		t.Errorf("name = %q, want experiment-dyn-checkout-v2", exp.Name)
	}
	if exp.Namespace != "production" {
		t.Errorf("namespace = %q, want production", exp.Namespace)
	}
	if exp.Spec.WorkloadType != experimentalv1.WorkloadTypeDeployment {
		t.Errorf("workloadType = %q, want Deployment", exp.Spec.WorkloadType)
	}
	if exp.Spec.Traffic != experimentalv1.TrafficModeNone {
		t.Errorf("traffic = %q, want none", exp.Spec.Traffic)
	}
	if exp.Spec.Replicas == nil || *exp.Spec.Replicas != 1 {
		t.Errorf("replicas = %v, want 1", exp.Spec.Replicas)
	}
	if exp.Spec.Enabled == nil || !*exp.Spec.Enabled {
		t.Errorf("enabled = %v, want true", exp.Spec.Enabled)
	}
}

func TestBuildExperimentNameAndNamespace(t *testing.T) {
	cases := []struct {
		name, fileNs, wantName, wantNs string
		wantErr                        bool
	}{
		{name: applyShortName, wantName: cliExpName, wantNs: defaultNamespace},
		{name: applyShortName, fileNs: applyTestNamespace, wantName: cliExpName, wantNs: applyTestNamespace},
		// The prefix comes from the mode, so a prefixed name is refused.
		{name: cliExpName, wantErr: true},
	}
	for _, tc := range cases {
		file := &ApplyFile{Name: tc.name, Namespace: tc.fileNs}
		file.Branch = "feature/checkout-v2"
		exp, err := BuildExperiment(file, defaultNamespace)
		if tc.wantErr {
			if err == nil {
				t.Errorf("BuildExperiment(name %q) should fail", tc.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("BuildExperiment(%+v) error: %v", file, err)
		}
		if exp.Name != tc.wantName || exp.Namespace != tc.wantNs {
			t.Errorf("got %s/%s, want %s/%s", exp.Namespace, exp.Name, tc.wantNs, tc.wantName)
		}
	}
}

func TestBuildExperimentModes(t *testing.T) {
	spec := experimentalv1.ExperimentSpec{Branch: globalsTestBranch}
	dynamic, err := BuildExperiment(&ApplyFile{Mode: modeDynamic, ExperimentSpec: spec}, defaultNamespace)
	if err != nil || dynamic.Name != "experiment-dyn-x" {
		t.Errorf("mode dynamic = %v, %v; want experiment-dyn-x", dynamic, err)
	}

	synced := &ApplyFile{Mode: modeSynced, ExperimentSpec: spec}
	_, err = BuildExperiment(synced, defaultNamespace)
	if err == nil || !strings.Contains(err.Error(), "rendered by the Helm chart") {
		t.Errorf("mode synced should be refused with a pointer to the chart, got %v", err)
	}

	bogus := &ApplyFile{Mode: "hybrid", ExperimentSpec: spec}
	if _, err := BuildExperiment(bogus, defaultNamespace); err == nil {
		t.Error("an unknown mode should be an error")
	}
}

func TestRenderedNamePrefixFollowsMode(t *testing.T) {
	cases := map[string]string{
		modeDynamic: "experiment-dyn-checkout-v2",
		modeSynced:  "experiment-syn-checkout-v2",
	}
	for mode, want := range cases {
		got, err := renderedName(applyShortName, mode)
		if err != nil || got != want {
			t.Errorf("renderedName(%q, %q) = %q, %v; want %q", applyShortName, mode, got, err, want)
		}
	}
	if _, err := renderedName("", modeDynamic); err == nil {
		t.Error("an empty name should be an error")
	}
	if _, err := renderedName("experiment-syn-x", modeSynced); err == nil {
		t.Error("a prefixed name should be an error in every mode")
	}
}

func TestBuildExperimentRequiresBranch(t *testing.T) {
	if _, err := BuildExperiment(&ApplyFile{}, "default"); err == nil {
		t.Error("expected an error when branch is missing")
	}
}

func TestRunApplyDryRunPrintsFullManifest(t *testing.T) {
	var out bytes.Buffer
	in := strings.NewReader("branch: feature/checkout-v2\ntraffic: none\n")
	err := runApply(context.Background(), &ApplyOptions{File: "-", Namespace: "default", DryRun: true}, &out, in)
	if err != nil {
		t.Fatalf("runApply() error: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"apiVersion: expo.aleynikov.org/v1",
		"kind: Experiment",
		"name: experiment-dyn-checkout-v2",
		"dry-run: 1 experiment(s) valid, not applied",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
}

func TestRunApplyDryRunReportsInvalidExperiment(t *testing.T) {
	var out bytes.Buffer
	// Split mode needs a host, so validation must fail before anything is applied.
	in := strings.NewReader("branch: feature/checkout-v2\ntraffic: split\n")
	err := runApply(context.Background(), &ApplyOptions{File: "-", Namespace: "default", DryRun: true}, &out, in)
	if err == nil {
		t.Fatalf("expected an error for split mode without a host, got output:\n%s", out.String())
	}
}

func TestApplyExperimentCreatesThenConfigures(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	ctx := context.Background()

	file, err := ParseApplyFile([]byte("branch: feature/checkout-v2\ntraffic: none\n"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := BuildExperiment(file, "production")
	if err != nil {
		t.Fatal(err)
	}

	verb, err := applyExperiment(ctx, c, exp)
	if err != nil || verb != "created" {
		t.Fatalf("first apply = %q, %v; want created", verb, err)
	}

	file, err = ParseApplyFile([]byte("branch: feature/checkout-v2\ntraffic: split\n" +
		"trafficPercent: 5\nhost: " + applyTestHost + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err = BuildExperiment(file, "production")
	if err != nil {
		t.Fatal(err)
	}
	verb, err = applyExperiment(ctx, c, exp)
	if err != nil || verb != "configured" {
		t.Fatalf("second apply = %q, %v; want configured", verb, err)
	}

	stored := &experimentalv1.Experiment{}
	key := types.NamespacedName{Name: cliExpName, Namespace: "production"}
	if err := c.Get(ctx, key, stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.Traffic != experimentalv1.TrafficModeSplit ||
		stored.Spec.Host == nil || *stored.Spec.Host != applyTestHost {
		t.Errorf("spec was not replaced by the second apply: %+v", stored.Spec)
	}
}

func newFakeClient(t *testing.T) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).Build()
}

func writeApplyFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "experiment.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunApplyWithCreatesThenConfigures(t *testing.T) {
	c := newFakeClient(t)
	newC := func() (client.Client, error) { return c, nil }
	path := writeApplyFile(t, "branch: feature/checkout-v2\ntraffic: none\n")
	opts := &ApplyOptions{File: path, Namespace: defaultNamespace}

	var out bytes.Buffer
	if err := runApplyWith(context.Background(), opts, &out, nil, newC); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if want := "experiment/" + cliExpName + " created in " + defaultNamespace; !strings.Contains(out.String(), want) {
		t.Errorf("first apply output %q, want it to contain %q", out.String(), want)
	}

	out.Reset()
	opts.File = writeApplyFile(t, "branch: feature/checkout-v2\ntraffic: none\nreplicas: 3\n")
	if err := runApplyWith(context.Background(), opts, &out, nil, newC); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if !strings.Contains(out.String(), "configured") {
		t.Errorf("second apply output %q, want configured", out.String())
	}
	stored := &experimentalv1.Experiment{}
	key := types.NamespacedName{Name: cliExpName, Namespace: defaultNamespace}
	if err := c.Get(context.Background(), key, stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.Replicas == nil || *stored.Spec.Replicas != 3 {
		t.Errorf("replicas = %v after configure, want 3", stored.Spec.Replicas)
	}
}

func TestRunApplyWithInvalidFileNeverReachesCluster(t *testing.T) {
	called := false
	newC := func() (client.Client, error) {
		called = true
		return nil, errors.New("no cluster")
	}
	// Split mode without a host is invalid, so nothing may be sent to the cluster.
	path := writeApplyFile(t, "branch: feature/checkout-v2\ntraffic: split\n")
	var out bytes.Buffer
	err := runApplyWith(context.Background(), &ApplyOptions{File: path, Namespace: defaultNamespace}, &out, nil, newC)
	if err == nil {
		t.Fatal("expected an error for an invalid experiment")
	}
	if called {
		t.Error("cluster client was constructed for an invalid experiment")
	}
}

func TestRunApplyWithReportsClientError(t *testing.T) {
	newC := func() (client.Client, error) { return nil, errors.New("kubeconfig missing") }
	path := writeApplyFile(t, "branch: feature/checkout-v2\n")
	var out bytes.Buffer
	err := runApplyWith(context.Background(), &ApplyOptions{File: path, Namespace: defaultNamespace}, &out, nil, newC)
	if err == nil || !strings.Contains(err.Error(), "kubeconfig missing") {
		t.Errorf("expected the client error, got %v", err)
	}
}

func TestReadExperimentFileErrors(t *testing.T) {
	if _, err := readExperimentFile(filepath.Join(t.TempDir(), "absent.yaml"), nil); err == nil {
		t.Error("expected an error for a missing file")
	}
	if _, err := ParseApplyFile([]byte("branch: [unclosed")); err == nil {
		t.Error("expected an error for malformed YAML")
	}
	if _, err := BuildExperiment(&ApplyFile{}, defaultNamespace); err == nil {
		t.Error("expected an error when branch is missing")
	}
}

// TestApplyExampleFiles keeps the short experiment files in examples/apply and
// examples/tag-propagation valid, so the documentation cannot drift from the
// format.
func TestApplyExampleFiles(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "examples", "apply", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no example files found in examples/apply")
	}
	paths = append(paths, filepath.Join("..", "..", "..", "examples", "tag-propagation", "experiments.yaml"))
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			var out bytes.Buffer
			opts := &ApplyOptions{File: path, Namespace: defaultNamespace, DryRun: true}
			if err := runApply(context.Background(), opts, &out, nil); err != nil {
				t.Errorf("%s is not valid: %v\n%s", path, err, out.String())
			}
		})
	}
}

const multiFile = `globals:
  mode: dynamic
  namespace: staging
experiments:
  - name: payment-retry
    branch: feature/payment-retry
    replicas: 2
    traffic: split
    trafficPercent: 5
    host: payments.example.com
  - name: payment-idempotency
    branch: feature/payment-idempotency
    replicas: 1
    traffic: none
`

func TestParseApplyFilesReadsAList(t *testing.T) {
	files, err := ParseApplyFiles([]byte(multiFile))
	if err != nil {
		t.Fatalf("ParseApplyFiles() error: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d experiments, want 2", len(files))
	}
	for _, f := range files {
		if f.Mode != modeDynamic || f.Namespace != applyTestNamespace {
			t.Errorf("globals not applied to %q: mode=%q namespace=%q", f.Name, f.Mode, f.Namespace)
		}
	}
}

func TestParseApplyFilesRejectsBadShapes(t *testing.T) {
	cases := map[string]string{
		"unknown top-level key": "globals:\n  mode: dynamic\nexperiments:\n  - branch: feature/x\nextra: 1\n",
		"empty list":            "experiments: []\n",
		"unknown entry key":     "experiments:\n  - branch: feature/x\n    mode2: dynamic\n",
		"apiVersion in list":    "apiVersion: expo.aleynikov.org/v1\nexperiments:\n  - branch: feature/x\n",
		"entry not a map":       "experiments:\n  - feature/x\n",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseApplyFiles([]byte(data)); err == nil {
				t.Errorf("expected an error")
			}
		})
	}
}

func TestParseApplyFileRejectsLists(t *testing.T) {
	if _, err := ParseApplyFile([]byte(multiFile)); err == nil {
		t.Error("ParseApplyFile should refuse a file with two experiments")
	}
}

func TestRunApplyWithMultiFileCreatesEveryExperiment(t *testing.T) {
	c := newFakeClient(t)
	newC := func() (client.Client, error) { return c, nil }
	opts := &ApplyOptions{File: writeApplyFile(t, multiFile), Namespace: defaultNamespace}

	var out bytes.Buffer
	if err := runApplyWith(context.Background(), opts, &out, nil, newC); err != nil {
		t.Fatalf("runApplyWith() error: %v", err)
	}
	for _, name := range []string{"experiment-dyn-payment-retry", "experiment-dyn-payment-idempotency"} {
		if !strings.Contains(out.String(), "experiment/"+name+" created in "+applyTestNamespace) {
			t.Errorf("output %q is missing the creation of %s", out.String(), name)
		}
		stored := &experimentalv1.Experiment{}
		key := types.NamespacedName{Name: name, Namespace: applyTestNamespace}
		if err := c.Get(context.Background(), key, stored); err != nil {
			t.Errorf("%s was not created: %v", name, err)
		}
	}
}

func TestRunApplyWithOneBadEntryAppliesNothing(t *testing.T) {
	c := newFakeClient(t)
	newC := func() (client.Client, error) { return c, nil }
	// The second entry has a prefixed name, so the whole file must be refused.
	data := "globals:\n  mode: dynamic\nexperiments:\n" +
		"  - name: good\n    branch: feature/good\n" +
		"  - name: experiment-dyn-bad\n    branch: feature/bad\n"
	opts := &ApplyOptions{File: writeApplyFile(t, data), Namespace: defaultNamespace}

	var out bytes.Buffer
	if err := runApplyWith(context.Background(), opts, &out, nil, newC); err == nil {
		t.Fatal("expected the file to be refused")
	}
	list := &experimentalv1.ExperimentList{}
	if err := c.List(context.Background(), list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Errorf("%d experiments were created from a file with an invalid entry", len(list.Items))
	}
}

func TestRunApplyDryRunPrintsEveryManifest(t *testing.T) {
	var out bytes.Buffer
	opts := &ApplyOptions{File: writeApplyFile(t, multiFile), Namespace: defaultNamespace, DryRun: true}
	if err := runApplyWith(context.Background(), opts, &out, nil, nil); err != nil {
		t.Fatalf("dry-run error: %v", err)
	}
	if n := strings.Count(out.String(), "kind: Experiment"); n != 2 {
		t.Errorf("dry-run printed %d manifests, want 2:\n%s", n, out.String())
	}
	if !strings.Contains(out.String(), "# dry-run: 2 experiment(s) valid") {
		t.Errorf("dry-run summary missing:\n%s", out.String())
	}
}

func TestBuildExperimentClustersShortName(t *testing.T) {
	file, err := ParseApplyFile([]byte("branch: feature/x\nclusters:\n  - staging-eu\n"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := BuildExperiment(file, defaultNamespace)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Spec.TargetClusters) != 1 || exp.Spec.TargetClusters[0] != "staging-eu" {
		t.Errorf("clusters not mapped to targetClusters: %v", exp.Spec.TargetClusters)
	}

	both := &ApplyFile{Clusters: []string{"a"}, ExperimentSpec: experimentalv1.ExperimentSpec{
		Branch: "feature/x", TargetClusters: []string{"b"}}}
	if _, err := BuildExperiment(both, defaultNamespace); err == nil {
		t.Error("setting clusters and targetClusters together should fail")
	}
}
