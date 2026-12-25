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
	"crypto/tls"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/rest"
)

// apiStub serves the discovery documents the manager reads: the core group and
// the groups of the kinds it watches. Other paths answer 404, so no request
// blocks on a real cluster.
func apiStub(t *testing.T) *rest.Config {
	t.Helper()
	resource := func(name, kind string, namespaced bool) string {
		return fmt.Sprintf(`{"name":%q,"singularName":"","namespaced":%t,"kind":%q,`+
			`"verbs":["create","delete","get","list","patch","update","watch"]}`, name, namespaced, kind)
	}
	list := func(gv string, resources ...string) string {
		return fmt.Sprintf(`{"kind":"APIResourceList","apiVersion":"v1","groupVersion":%q,"resources":[%s]}`,
			gv, strings.Join(resources, ","))
	}
	group := func(name string) string {
		const version = "v1"
		gv := name + "/" + version
		return fmt.Sprintf(`{"name":%q,"versions":[{"groupVersion":%q,"version":%q}],`+
			`"preferredVersion":{"groupVersion":%q,"version":%q}}`, name, gv, version, gv, version)
	}
	docs := map[string]string{
		"/api": `{"kind":"APIVersions","versions":["v1"]}`,
		"/api/v1": list("v1", resource("services", "Service", true), resource("configmaps", "ConfigMap", true),
			resource("pods", "Pod", true), resource("events", "Event", true), resource("secrets", "Secret", true),
			resource("endpoints", "Endpoints", true), resource("namespaces", "Namespace", false)),
		"/apis": fmt.Sprintf(`{"kind":"APIGroupList","apiVersion":"v1","groups":[%s]}`, strings.Join([]string{
			group("apps"), group("networking.k8s.io"), group("expo.aleynikov.org"),
			group("gateway.networking.k8s.io"), group("coordination.k8s.io"),
		}, ",")),
		"/apis/apps/v1": list("apps/v1", resource("deployments", "Deployment", true),
			resource("statefulsets", "StatefulSet", true)),
		"/apis/networking.k8s.io/v1":  list("networking.k8s.io/v1", resource("ingresses", "Ingress", true)),
		"/apis/expo.aleynikov.org/v1": list("expo.aleynikov.org/v1", resource("experiments", "Experiment", true)),
		"/apis/gateway.networking.k8s.io/v1": list("gateway.networking.k8s.io/v1",
			resource("httproutes", "HTTPRoute", true)),
		"/apis/coordination.k8s.io/v1": list("coordination.k8s.io/v1", resource("leases", "Lease", true)),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if doc, ok := docs[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(doc))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":404}`))
	}))
	t.Cleanup(srv.Close)
	return &rest.Config{Host: srv.URL}
}

// quietFlags returns flags that bind no port and no certificate: the metrics
// and probe servers are off, and the webhook server is off.
// Shared fixtures for the flag and manager tests.
const (
	nginxBackend = "nginx"
	westCluster  = "us-west-1"
)

func quietFlags() *flags {
	f := &flags{
		metricsAddr:    "0",
		probeAddr:      "0",
		webhookPort:    -1,
		trafficBackend: nginxBackend,
	}
	return f
}

func TestBindFlagsDefaults(t *testing.T) {
	f := bindFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	if f.metricsAddr != "0" || f.probeAddr != ":8081" || f.webhookPort != 9443 {
		t.Errorf("defaults = metrics %q probe %q webhook %d", f.metricsAddr, f.probeAddr, f.webhookPort)
	}
	if f.trafficBackend != nginxBackend || !f.secureMetrics || f.enableHTTP2 {
		t.Errorf("defaults = backend %q secure %v http2 %v", f.trafficBackend, f.secureMetrics, f.enableHTTP2)
	}
}

func TestBindFlagsParsesOverrides(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := bindFlags(fs)
	err := fs.Parse([]string{
		"--webhook-port=-1", "--valid-cluster-names=a,b", "--traffic-backend=gateway",
		"--group-edge-isolation", "--metrics-secure=false", "--git-webhook-addr=:8444",
	})
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if f.webhookPort != -1 || f.validClusterNames != "a,b" || f.trafficBackend != "gateway" ||
		!f.groupEdgeIsolation || f.secureMetrics || f.gitWebhookAddr != ":8444" {
		t.Errorf("parsed flags = %+v", f)
	}
}

func TestParseClusterNames(t *testing.T) {
	tests := []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{westCluster, []string{westCluster}},
		{" us-west-1 , eu-central-1 ", []string{westCluster, "eu-central-1"}},
	}
	for _, tt := range tests {
		if got := parseClusterNames(tt.raw); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parseClusterNames(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestTLSOptionsDisableHTTP2UnlessEnabled(t *testing.T) {
	if n := len(tlsOptions(true)); n != 0 {
		t.Errorf("tlsOptions(true) has %d options, want none", n)
	}
	opts := tlsOptions(false)
	if len(opts) != 1 {
		t.Fatalf("tlsOptions(false) has %d options, want 1", len(opts))
	}
	c := &tls.Config{}
	opts[0](c)
	if !reflect.DeepEqual(c.NextProtos, []string{"http/1.1"}) {
		t.Errorf("NextProtos = %q, want http/1.1 only", c.NextProtos)
	}
}

func TestWebhookServerOptionsUseCertPath(t *testing.T) {
	plain := webhookServerOptions(9443, "", "tls.crt", "tls.key", nil)
	if plain.CertDir != "" || plain.Port != 9443 {
		t.Errorf("options without a cert path = %+v", plain)
	}
	withCert := webhookServerOptions(8443, "/certs", "server.crt", "server.key", nil)
	if withCert.CertDir != "/certs" || withCert.CertName != "server.crt" || withCert.KeyName != "server.key" {
		t.Errorf("options with a cert path = %+v", withCert)
	}
}

func TestMetricsServerOptionsSecureFiltersRequests(t *testing.T) {
	secure := metricsServerOptions(":8443", true, "", "tls.crt", "tls.key", nil)
	if secure.FilterProvider == nil || !secure.SecureServing {
		t.Errorf("secure metrics options = %+v, want authn/authz and TLS", secure)
	}
	insecure := metricsServerOptions(":8080", false, "/m", "m.crt", "m.key", nil)
	if insecure.FilterProvider != nil || insecure.SecureServing || insecure.CertDir != "/m" {
		t.Errorf("insecure metrics options = %+v", insecure)
	}
}

func TestResolveBackend(t *testing.T) {
	cfg := apiStub(t)
	backend, err := resolveBackend(cfg, nginxBackend)
	if err != nil || backend != nginxBackend {
		t.Fatalf("resolveBackend(nginx) = %q, %v", backend, err)
	}
	if _, err := resolveBackend(cfg, "bogus"); err == nil {
		t.Error("resolveBackend accepted an unknown backend")
	}
}

func TestNewManagerRejectsUnknownBackend(t *testing.T) {
	f := quietFlags()
	f.trafficBackend = "bogus"
	if _, _, err := newManager(apiStub(t), f, nil); err == nil {
		t.Fatal("newManager accepted an unknown backend")
	}
}

// registerCollector fails when the collector is already registered, so a second
// registration in the same process must report it.
func TestRegisterCollectorTwiceFails(t *testing.T) {
	mgr, _, err := newManager(apiStub(t), quietFlags(), nil)
	if err != nil {
		t.Fatalf("newManager() error: %v", err)
	}
	reg := prometheus.NewRegistry()
	if err := registerCollector(reg, mgr); err != nil {
		t.Fatalf("first registerCollector() error: %v", err)
	}
	if err := registerCollector(reg, mgr); err == nil {
		t.Error("registerCollector() accepted a second registration")
	}
}

func TestRequestWebhookServerWithoutCertificateLeavesAdmissionOff(t *testing.T) {
	mgr, _, err := newManager(apiStub(t), quietFlags(), nil)
	if err != nil {
		t.Fatalf("newManager() error: %v", err)
	}
	f := quietFlags()
	f.webhookPort = 9443
	f.webhookCertPath = t.TempDir()
	requestWebhookServer(mgr, f)
}

// TestRunStopsWithCancelledContext is the only test that sets up the experiment
// controller: its name must be unique in the process, so no other test may
// repeat the setup.
func TestRunStopsWithCancelledContext(t *testing.T) {
	cfg := apiStub(t)
	t.Setenv("KUBECONFIG", writeKubeconfig(t, cfg.Host))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, quietFlags()); err != nil {
		t.Errorf("run() with a cancelled context = %v, want nil", err)
	}
}

// writeKubeconfig writes a kubeconfig for host and returns its path.
func writeKubeconfig(t *testing.T, host string) string {
	t.Helper()
	cfg := "apiVersion: v1\nkind: Config\nclusters:\n- name: stub\n  cluster:\n    server: " + host +
		"\ncontexts:\n- name: stub\n  context:\n    cluster: stub\n    user: stub\ncurrent-context: stub\n" +
		"users:\n- name: stub\n  user:\n    token: test\n"
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
