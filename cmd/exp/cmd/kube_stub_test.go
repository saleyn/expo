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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// stubAPIServer answers the discovery calls and the Experiment collection of
// one namespace. It records each request body it receives, keyed by method
// and path.
type stubAPIServer struct {
	*httptest.Server
	requests []string
	bodies   []string
}

const experimentsPath = "/apis/expo.aleynikov.org/v1/namespaces/"

// labelApp is the baseline label key the stub Experiment selects by.
const labelApp = "app"

func newStubAPIServer(t *testing.T, createStatus int) *stubAPIServer {
	t.Helper()
	s := &stubAPIServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		s.requests = append(s.requests, key)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api":
			_, _ = fmt.Fprint(w, `{"kind":"APIVersions","versions":[]}`)
		case r.URL.Path == "/apis":
			_, _ = fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[`+
				`{"name":"expo.aleynikov.org","versions":[{"groupVersion":"expo.aleynikov.org/v1","version":"v1"}],`+
				`"preferredVersion":{"groupVersion":"expo.aleynikov.org/v1","version":"v1"}}]}`)
		case r.URL.Path == "/apis/expo.aleynikov.org/v1":
			_, _ = fmt.Fprint(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"expo.aleynikov.org/v1",`+
				`"resources":[{"name":"experiments","singularName":"experiment","namespaced":true,`+
				`"kind":"Experiment","verbs":["create","delete","get","list","patch","update","watch"]}]}`)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, experimentsPath):
			body, _ := io.ReadAll(r.Body)
			s.bodies = append(s.bodies, string(body))
			w.WriteHeader(createStatus)
			if createStatus >= 400 {
				_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"denied","code":`+
					fmt.Sprint(createStatus)+`}`)
				return
			}
			_, _ = w.Write(body)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":404}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// useKubeconfig points KUBECONFIG at a kubeconfig for url for the test.
func useKubeconfig(t *testing.T, url string) {
	t.Helper()
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: stub
  cluster:
    server: %s
contexts:
- name: stub
  context:
    cluster: stub
    user: stub
current-context: stub
users:
- name: stub
  user:
    token: test
`, url)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
}

func TestNewClientUsesKubeconfig(t *testing.T) {
	s := newStubAPIServer(t, http.StatusCreated)
	useKubeconfig(t, s.URL)
	c, err := newClient()
	if err != nil {
		t.Fatalf("newClient() error: %v", err)
	}
	if c == nil {
		t.Fatal("newClient() returned a nil client")
	}
}

func TestNewClientReportsMissingKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("HOME", t.TempDir())
	if _, err := newClient(); err == nil {
		t.Fatal("newClient() returned no error without a kubeconfig")
	}
}

func TestExperimentSchemeKnowsExperiments(t *testing.T) {
	s, err := experimentScheme()
	if err != nil {
		t.Fatalf("experimentScheme() error: %v", err)
	}
	if !s.Recognizes(experimentalv1.SchemeGroupVersion.WithKind("Experiment")) {
		t.Error("scheme does not recognize the Experiment kind")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("closed") }

func TestWriteJSONReportsWriterErrors(t *testing.T) {
	if err := writeJSON(failingWriter{}, map[string]int{"a": 1}); err == nil {
		t.Error("writeJSON() returned no error for a failing writer")
	}
	if err := writeJSON(failingWriter{}, make(chan int)); err == nil {
		t.Error("writeJSON() returned no error for an unencodable value")
	}
}

func TestRunCreateSendsExperiment(t *testing.T) {
	s := newStubAPIServer(t, http.StatusCreated)
	useKubeconfig(t, s.URL)
	opts := &CreateOptions{
		Namespace:      cliNamespaceOther,
		Workload:       defaultWorkloadType,
		Replicas:       2,
		Traffic:        trafficSplit,
		Host:           applyTestHost,
		TrafficPercent: 5,
		Enabled:        true,
		TTL:            "7d",
		Baseline:       map[string]string{labelApp: "payments"},
	}
	if err := runCreate("feature/checkout-v2", opts); err != nil {
		t.Fatalf("runCreate() error: %v", err)
	}
	if len(s.bodies) != 1 {
		t.Fatalf("POSTs = %d, want 1", len(s.bodies))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(s.bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	meta := sent["metadata"].(map[string]any)
	if meta["name"] != cliExpName {
		t.Errorf("name = %v, want experiment-dyn-checkout-v2", meta["name"])
	}
	spec := sent["spec"].(map[string]any)
	if spec["host"] != applyTestHost || spec["ttl"] != "7d" {
		t.Errorf("spec = %v, want host and ttl", spec)
	}
}

func TestRunCreateReportsServerRejection(t *testing.T) {
	s := newStubAPIServer(t, http.StatusForbidden)
	useKubeconfig(t, s.URL)
	opts := &CreateOptions{Namespace: cliNamespaceOther, Workload: defaultWorkloadType, Replicas: 1, Traffic: trafficNone}
	err := runCreate("feature/x", opts)
	if err == nil || !strings.Contains(err.Error(), "failed to create experiment") {
		t.Fatalf("runCreate() error = %v, want a create failure", err)
	}
}

func TestRunCreateNeedsKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("HOME", t.TempDir())
	opts := &CreateOptions{Namespace: cliNamespaceOther, Workload: defaultWorkloadType, Replicas: 1, Traffic: trafficNone}
	if err := runCreate("feature/x", opts); err == nil {
		t.Fatal("runCreate() returned no error without a kubeconfig")
	}
}
