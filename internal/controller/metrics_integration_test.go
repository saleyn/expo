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

package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// scrapeCollector serves the collector over HTTP and returns the body, as a
// Prometheus scrape of the endpoint would read it.
func scrapeCollector(c prometheus.Collector) string {
	reg := prometheus.NewPedanticRegistry()
	Expect(reg.Register(c)).To(Succeed())
	srv := httptest.NewServer(promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	Expect(err).NotTo(HaveOccurred())
	return string(body)
}

// seriesLines returns the scrape lines of one metric for test experiments.
func seriesLines(body, metric string) []string {
	var lines []string
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, metric+"{") && strings.Contains(line, `experiment="test-61-`) {
			lines = append(lines, line)
		}
	}
	return lines
}

// metricsBaselineApp is the baselineSelector value of the all-mode experiment.
const metricsBaselineApp = "production"

// The suite runs the reconciler in the background. A disabled experiment only
// has its phase patched by the reconciler, so the status values the test sets
// stay as written. The TTL experiment stays enabled until the test disables it.
var _ = Describe("Expo metrics against the API server", func() {
	It("should expose the fleet state and count a TTL disable", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		newExp := func(name string, traffic experimentalv1.TrafficMode, enabled bool) *experimentalv1.Experiment {
			return &experimentalv1.Experiment{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
				Spec: experimentalv1.ExperimentSpec{
					Branch:       testBranch,
					WorkloadType: experimentalv1.WorkloadTypeDeployment,
					Traffic:      traffic,
					Enabled:      &enabled,
				},
			}
		}
		// setStatus writes the status, re-reading the object on each try so a
		// conflict with the background reconciler is retried.
		setStatus := func(exp *experimentalv1.Experiment, status experimentalv1.ExperimentStatus) {
			Eventually(func() error {
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(exp), exp); err != nil {
					return err
				}
				exp.Status = status
				return k8sClient.Status().Update(ctx, exp)
			}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		}

		none := newExp("test-61-none", experimentalv1.TrafficModeNone, false)
		all := newExp("test-61-all", experimentalv1.TrafficModeAll, false)
		all.Spec.BaselineSelector = map[string]string{"app": metricsBaselineApp}
		split := newExp("test-61-split", experimentalv1.TrafficModeSplit, false)
		split.Spec.Host = new("checkout.example.com")
		ttlMode := "1h"
		ttl := newExp("test-61-ttl", experimentalv1.TrafficModeNone, true)
		ttl.Spec.TTL = &ttlMode
		for _, exp := range []*experimentalv1.Experiment{none, all, split, ttl} {
			Expect(k8sClient.Create(ctx, exp)).To(Succeed())
		}
		// The background reconciler records Disabled once and reports 0% for
		// a disabled experiment. Status writes do not start a pass, so after
		// that it leaves the statuses below alone.
		for _, exp := range []*experimentalv1.Experiment{none, all, split} {
			Eventually(func() (experimentalv1.ExperimentPhase, error) {
				err := k8sClient.Get(ctx, client.ObjectKeyFromObject(exp), exp)
				return exp.Status.Phase, err
			}, 10*time.Second, 100*time.Millisecond).Should(Equal(experimentalv1.PhaseDisabled))
		}

		setStatus(none, experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning, TrafficServing: "0%"})
		setStatus(all, experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning, TrafficServing: "2%"})
		setStatus(split, experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning, TrafficServing: "10%"})
		setStatus(ttl, experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning})

		counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonTTL, "")
		before := testutil.ToFloat64(counter)

		// The API server sets the creation time to now, so backdate the in-memory
		// copy, which is the one the expiry check reads. The object is re-read on
		// each try, so a conflict with the background reconciler is retried.
		reconciler := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		Eventually(func() (bool, error) {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(ttl), ttl); err != nil {
				return false, err
			}
			ttl.CreationTimestamp = metav1.NewTime(time.Now().Add(-48 * time.Hour))
			return reconciler.handleTTLExpiration(ctx, ttl)
		}, 10*time.Second, 100*time.Millisecond).Should(BeTrue())
		// The stored creation time is recent, so a background pass
		// would run the experiment again. Disabling it keeps the status
		// below.
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(ttl), ttl); err != nil {
				return err
			}
			ttl.Spec.Enabled = new(false)
			return k8sClient.Update(ctx, ttl)
		}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
		setStatus(ttl, experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseDisabled})

		Expect(testutil.ToFloat64(counter)).To(Equal(before + 1))

		body := scrapeCollector(&ExperimentCollector{Reader: k8sClient})

		info := seriesLines(body, "expo_experiment_info")
		Expect(info).To(HaveLen(4))
		Expect(strings.Join(info, "\n")).To(ContainSubstring(`experiment="test-61-ttl"`))
		var ttlInfo string
		for _, line := range info {
			if strings.Contains(line, `experiment="test-61-ttl"`) {
				ttlInfo = line
			}
		}
		Expect(ttlInfo).To(ContainSubstring(`phase="Disabled"`))
		Expect(ttlInfo).To(HaveSuffix(" 1"))

		percent := seriesLines(body, "expo_experiment_traffic_percent")
		Expect(percent).To(HaveLen(1), "only the split experiment has a traffic percent")
		Expect(percent[0]).To(ContainSubstring(`experiment="test-61-split"`))
		Expect(percent[0]).To(HaveSuffix(" 10"))
	})
})
