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
	"context"
	"path/filepath"
	"testing"

	"k8s.io/client-go/rest"
)

func TestRunFailsWithoutKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("HOME", t.TempDir())
	if err := run(context.Background(), quietFlags()); err == nil {
		t.Fatal("run() returned no error without a kubeconfig")
	}
}

func TestRunFailsOnUnknownBackend(t *testing.T) {
	cfg := apiStub(t)
	t.Setenv("KUBECONFIG", writeKubeconfig(t, cfg.Host))
	f := quietFlags()
	f.trafficBackend = "bogus"
	if err := run(context.Background(), f); err == nil {
		t.Fatal("run() accepted an unknown traffic backend")
	}
}

func TestResolveBackendFailsWithoutDiscovery(t *testing.T) {
	// No server answers at this address, so discovery fails for auto.
	cfg := &rest.Config{Host: "http://127.0.0.1:1"}
	if _, err := resolveBackend(cfg, "auto"); err == nil {
		t.Fatal("resolveBackend(auto) succeeded without an API server")
	}
}

func TestRegisterHealthChecksAddsBothChecks(t *testing.T) {
	mgr, _, err := newManager(apiStub(t), quietFlags(), nil)
	if err != nil {
		t.Fatalf("newManager() error: %v", err)
	}
	if err := registerHealthChecks(mgr); err != nil {
		t.Fatalf("registerHealthChecks() error: %v", err)
	}
}
