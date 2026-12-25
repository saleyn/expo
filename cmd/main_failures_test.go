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
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

const (
	unreachableHost = "http://127.0.0.1:1"
	childEnv        = "EXPO_MAIN_TEST_CHILD"
	testCertFile    = "tls.crt"
	testKeyFile     = "tls.key"
	testWebhookPort = 9443
)

var errAddFailed = errors.New("add failed")

func TestRunValidatesClusterNamesBeforeConnecting(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("HOME", t.TempDir())
	f := quietFlags()
	f.validClusterNames = "us-west-1, eu-central-1"
	if err := run(t.Context(), f); err == nil {
		t.Fatal("run() returned no error without a kubeconfig")
	}
}

func TestNewManagerFailsWhenAPIServerIsUnreachable(t *testing.T) {
	cfg := &rest.Config{Host: unreachableHost}
	if _, _, err := newManager(cfg, quietFlags(), nil); err == nil {
		t.Fatal("newManager() succeeded without an API server")
	}
}

func TestNewManagerRegistersAdmissionWhenWebhookPortIsSet(t *testing.T) {
	f := quietFlags()
	f.webhookPort = testWebhookPort
	mgr, backend, err := newManager(apiStub(t), f, nil)
	if err != nil {
		t.Fatalf("newManager() error: %v", err)
	}
	if mgr == nil || backend != nginxBackend {
		t.Fatalf("newManager() = %v, %q; want a manager and %q", mgr, backend, nginxBackend)
	}
}

func TestSetupManagerFailsWithoutExperimentKind(t *testing.T) {
	// A scheme that lacks the Experiment types makes the controller setup
	// fail before it registers, so no controller name is taken.
	mgr, err := ctrl.NewManager(apiStub(t), ctrl.Options{
		Scheme:  runtime.NewScheme(),
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		t.Fatalf("ctrl.NewManager() error: %v", err)
	}
	if err := setupManager(mgr, quietFlags(), nginxBackend); err == nil {
		t.Fatal("setupManager() succeeded without the Experiment kind")
	}
}

func TestRequestWebhookServerWithCertificateStartsServer(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{testCertFile, testKeyFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mgr, _, err := newManager(apiStub(t), quietFlags(), nil)
	if err != nil {
		t.Fatalf("newManager() error: %v", err)
	}
	f := quietFlags()
	f.webhookPort = testWebhookPort
	f.webhookCertPath = dir
	f.webhookCertName = testCertFile
	f.webhookCertKey = testKeyFile
	requestWebhookServer(mgr, f)
	if mgr.GetWebhookServer() == nil {
		t.Fatal("the webhook server was not requested")
	}
}

// TestSetupGitWebhookServerExitsWhenAddFails runs in a child process, since
// the function exits the process when the manager rejects the server.
func TestSetupGitWebhookServerExitsWhenAddFails(t *testing.T) {
	if os.Getenv(childEnv) == "1" {
		setupGitWebhookServer(&stubHost{addErr: errAddFailed}, "127.0.0.1:0")
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSetupGitWebhookServerExitsWhenAddFails$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("child exit = %v, want exit status 1", err)
	}
}

// recorderManager records the names of the event recorders it hands out.
type recorderManager struct {
	manager.Manager
	names []string
}

func (m *recorderManager) GetEventRecorder(name string) recorder.EventRecorder {
	m.names = append(m.names, name)
	return m.Manager.GetEventRecorder(name)
}

// TestSetupManagerRequestsEventRecorder stops at the missing Experiment kind,
// as TestSetupManagerFailsWithoutExperimentKind does, because the controller
// can be set up only once per process. The reconciler is built before that.
func TestSetupManagerRequestsEventRecorder(t *testing.T) {
	mgr, err := ctrl.NewManager(apiStub(t), ctrl.Options{
		Scheme:  runtime.NewScheme(),
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		t.Fatalf("NewManager() error: %v", err)
	}
	rec := &recorderManager{Manager: mgr}
	if err := setupManager(rec, quietFlags(), nginxBackend); err == nil {
		t.Fatal("setupManager() succeeded without the Experiment kind")
	}
	if len(rec.names) != 1 || rec.names[0] != "experiment-controller" {
		t.Fatalf("event recorders requested = %q, want experiment-controller", rec.names)
	}
}
