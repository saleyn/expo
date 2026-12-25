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
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// stubHost is a webhookHost that records the runnables added to it.
type stubHost struct {
	c      client.Client
	added  []manager.Runnable
	addErr error
}

func (h *stubHost) GetClient() client.Client { return h.c }

func (h *stubHost) Add(r manager.Runnable) error {
	h.added = append(h.added, r)
	return h.addErr
}

func TestSetupGitWebhookServerAddsRunnable(t *testing.T) {
	for _, env := range gitWebhookSecretEnv {
		t.Setenv(env, "")
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "s3cret")
	host := &stubHost{c: fake.NewClientBuilder().Build()}

	setupGitWebhookServer(host, ":0")

	if len(host.added) != 1 {
		t.Fatalf("manager got %d runnables, want 1", len(host.added))
	}
}

func TestWebhookCertsPresentDefaultDirectory(t *testing.T) {
	// An empty dir means the controller-runtime default under the temp dir.
	// TMPDIR points that at a fresh directory, so the test controls it.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	defaultDir := filepath.Join(tmp, "k8s-webhook-server", "serving-certs")
	if err := os.MkdirAll(defaultDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if webhookCertsPresent("", "tls.crt", "tls.key") {
		t.Fatal("empty default directory reported certificates")
	}
	for _, name := range []string{"tls.crt", "tls.key"} {
		if err := os.WriteFile(filepath.Join(defaultDir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !webhookCertsPresent("", "tls.crt", "tls.key") {
		t.Error("default directory with both files reported no certificates")
	}
}
