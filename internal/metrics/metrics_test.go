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

package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// TestMetricNamesAndLabels checks each metric's name, type and label set, so a
// rename shows up here rather than in operators' dashboards.
func TestMetricNamesAndLabels(t *testing.T) {
	cases := []struct {
		name     string
		collect  prometheus.Collector
		run      func()
		expected string
	}{
		{
			name:    "auto disables",
			collect: AutoDisables,
			run:     func() { AutoDisables.WithLabelValues(ReasonTTL, "github").Inc() },
			expected: `
# HELP expo_experiment_auto_disables_total Experiments the controller disabled automatically, by reason and git provider.
# TYPE expo_experiment_auto_disables_total counter
expo_experiment_auto_disables_total{provider="github",reason="ttl"} 1
`,
		},
		{
			name:    "git webhook events",
			collect: GitWebhookEvents,
			run:     func() { GitWebhookEvents.WithLabelValues("gitlab", ResultRejectedSignature).Inc() },
			expected: `
# HELP expo_git_webhook_events_total Git webhook requests received, by provider and result.
# TYPE expo_git_webhook_events_total counter
expo_git_webhook_events_total{provider="gitlab",result="rejected_signature"} 1
`,
		},
		{
			name:    "admission reviews",
			collect: AdmissionReviews,
			run:     func() { AdmissionReviews.WithLabelValues(AdmissionDenied, AdmissionReasonPrereq).Inc() },
			expected: `
# HELP expo_admission_reviews_total Experiment admission reviews, by result and the check that denied them.
# TYPE expo_admission_reviews_total counter
expo_admission_reviews_total{reason="traffic_prereq",result="denied"} 1
`,
		},
		{
			name:    "traffic backend info",
			collect: TrafficBackendInfo,
			run:     func() { TrafficBackendInfo.WithLabelValues("nginx").Set(1) },
			expected: `
# HELP expo_traffic_backend_info Traffic backend in effect. Always 1; the backend label holds its name.
# TYPE expo_traffic_backend_info gauge
expo_traffic_backend_info{backend="nginx"} 1
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.run()
			if err := testutil.CollectAndCompare(tc.collect, strings.NewReader(tc.expected)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestScrapeListsSeries serves the controller-runtime registry over HTTP, as the
// metrics endpoint does, and checks that a scrape lists the expo_ series.
func TestScrapeListsSeries(t *testing.T) {
	TrafficBackendInfo.WithLabelValues("nginx").Set(1)
	AutoDisables.WithLabelValues(ReasonTTL, "").Inc()

	srv := httptest.NewServer(promhttp.HandlerFor(ctrlmetrics.Registry, promhttp.HandlerOpts{}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`expo_traffic_backend_info{backend="nginx"} 1`,
		`expo_experiment_auto_disables_total{provider="",reason="ttl"}`,
		"expo_git_webhook_events_total",
		"expo_admission_reviews_total",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("scrape is missing %q", want)
		}
	}
}
