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
)

func TestWebhookCertsPresent(t *testing.T) {
	dir := t.TempDir()
	if webhookCertsPresent(dir, "tls.crt", "tls.key") {
		t.Fatal("empty directory reported certificates")
	}
	if err := os.WriteFile(filepath.Join(dir, "tls.crt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if webhookCertsPresent(dir, "tls.crt", "tls.key") {
		t.Fatal("certificate without key reported as present")
	}
	if err := os.WriteFile(filepath.Join(dir, "tls.key"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !webhookCertsPresent(dir, "tls.crt", "tls.key") {
		t.Fatal("certificate and key not reported as present")
	}
}
