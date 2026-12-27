//go:build e2e
// +build e2e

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

package e2e

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/saleyn/expo/test/utils"
)

const (
	metricsTestNamespace = "metrics-test"
	metricsProdName      = "metrics-prod"
	// metricsScrapeBinding lets the controller's service account read the
	// metrics endpoint; this spec scrapes with that account's token.
	metricsScrapeBinding = "expo-metrics-e2e-binding"
	metricsSplitPercent  = 15
)

// metricSample is one line of the Prometheus text format.
type metricSample struct {
	labels map[string]string
	value  float64
}

// parseMetric returns the samples of the named metric in a text-format scrape.
func parseMetric(scrape, name string) []metricSample {
	var out []metricSample
	for line := range strings.SplitSeq(scrape, "\n") {
		rest, ok := strings.CutPrefix(line, name)
		if !ok || (rest != "" && rest[0] != '{' && rest[0] != ' ') {
			continue
		}
		s := metricSample{labels: map[string]string{}}
		if body, tail, ok := strings.Cut(strings.TrimPrefix(rest, "{"), "}"); ok && rest[0] == '{' {
			for pair := range strings.SplitSeq(body, ",") {
				if k, v, ok := strings.Cut(pair, "="); ok {
					s.labels[k] = strings.Trim(v, `"`)
				}
			}
			rest = tail
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(rest), 64)
		if err != nil {
			continue
		}
		s.value = v
		out = append(out, s)
	}
	return out
}

// samplesIn keeps the samples whose labels include every given pair.
func samplesIn(samples []metricSample, want map[string]string) []metricSample {
	var out []metricSample
	for _, s := range samples {
		match := true
		for k, v := range want {
			if s.labels[k] != v {
				match = false
				break
			}
		}
		if match {
			out = append(out, s)
		}
	}
	return out
}

// ttlDisables returns the TTL auto-disable counter summed over the scrapes of
// all manager pods. Only the leader counts, and a pod that has not counted
// yet has no series.
func ttlDisables(scrapes []string) float64 {
	var total float64
	for _, body := range scrapes {
		for _, s := range samplesIn(parseMetric(body, "expo_experiment_auto_disables_total"),
			map[string]string{"reason": "ttl"}) {
			total += s.value
		}
	}
	return total
}

// fleetSamples returns the samples of the named fleet gauge for the test
// namespace, from each pod's scrape, in the same order.
func fleetSamples(scrapes []string, name string, extra map[string]string) [][]metricSample {
	want := map[string]string{"namespace": metricsTestNamespace}
	for k, v := range extra {
		want[k] = v
	}
	out := make([][]metricSample, len(scrapes))
	for i, body := range scrapes {
		out[i] = samplesIn(parseMetric(body, name), want)
	}
	return out
}

// exporting returns the samples of the pods that export any, and how many pods
// do. The fleet gauges come from the leader only.
func exporting(perPod [][]metricSample) ([]metricSample, int) {
	var all []metricSample
	pods := 0
	for _, samples := range perPod {
		if len(samples) > 0 {
			pods++
			all = append(all, samples...)
		}
	}
	return all, pods
}

// managerPods returns the manager pods that are not shutting down.
func managerPods() []string {
	GinkgoHelper()
	out, err := utils.Run(exec.Command("kubectl", "get", "pods", "-n", namespace,
		"-l", "control-plane=controller-manager", "-o", "json"))
	Expect(err).NotTo(HaveOccurred())
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string  `json:"name"`
				DeletionTimestamp *string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	Expect(json.Unmarshal([]byte(out), &list)).To(Succeed())
	var pods []string
	for _, p := range list.Items {
		if p.Metadata.DeletionTimestamp == nil && p.Status.Phase == "Running" {
			pods = append(pods, p.Metadata.Name)
		}
	}
	return pods
}

var _ = Describe("Expo metrics on the live endpoint", Ordered, func() {
	// The manager runs more than one replica. Each pod is scraped through its
	// own port-forward: a Service forward reaches one pod, which may be the
	// standby, whose counters never move.
	var (
		forwards []*exec.Cmd
		baseURLs []string
		token    string
		client   = &http.Client{
			Timeout: 10 * time.Second,
			// The metrics server uses a self-signed serving certificate.
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		}
	)

	// scrape returns one scrape per manager pod.
	scrape := func() []string {
		GinkgoHelper()
		bodies := make([]string, len(baseURLs))
		for i, base := range baseURLs {
			Eventually(func(g Gomega) {
				req, err := http.NewRequest(http.MethodGet, base+"/metrics", nil)
				g.Expect(err).NotTo(HaveOccurred())
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := client.Do(req)
				g.Expect(err).NotTo(HaveOccurred())
				defer func() { _ = resp.Body.Close() }()
				data, err := io.ReadAll(resp.Body)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(resp.StatusCode).To(Equal(http.StatusOK), string(data))
				bodies[i] = string(data)
			}, 60*time.Second, 2*time.Second).Should(Succeed())
		}
		return bodies
	}

	apply := func(manifest string) {
		GinkgoHelper()
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(manifest)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	}

	experiment := func(name, extra string) string {
		return fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
%s`, name, metricsTestNamespace, extra)
	}

	BeforeAll(func() {
		By("creating the namespace and a production Deployment for the all-mode experiment")
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", metricsTestNamespace))
		Expect(err).NotTo(HaveOccurred())
		apply(fmt.Sprintf(`
apiVersion: apps/v1
kind: Deployment
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  replicas: 1
  selector:
    matchLabels:
      app: %[1]s
  template:
    metadata:
      labels:
        app: %[1]s
    spec:
      containers:
      - name: app
        image: %[3]s
        args: ["netexec", "--http-port=8080"]
`, metricsProdName, metricsTestNamespace, agnhostImage))
		_, err = utils.Run(exec.Command("kubectl", "rollout", "status", "-n", metricsTestNamespace,
			"deployment/"+metricsProdName, "--timeout=300s"))
		Expect(err).NotTo(HaveOccurred())

		By("letting the controller's service account read the metrics endpoint")
		_, _ = utils.Run(exec.Command("kubectl", "delete", "clusterrolebinding", metricsScrapeBinding,
			"--ignore-not-found=true"))
		_, err = utils.Run(exec.Command("kubectl", "create", "clusterrolebinding", metricsScrapeBinding,
			"--clusterrole=metrics-reader", fmt.Sprintf("--serviceaccount=%s:%s", namespace, serviceAccountName)))
		Expect(err).NotTo(HaveOccurred())
		token, err = serviceAccountToken()
		Expect(err).NotTo(HaveOccurred())
		Expect(token).NotTo(BeEmpty())

		By("waiting for the manager rollout, so no replica is shutting down")
		_, err = utils.Run(exec.Command("kubectl", "rollout", "status", "deployment/expo-controller-manager",
			"-n", namespace, "--timeout=180s"))
		Expect(err).NotTo(HaveOccurred())
		var pods []string
		Eventually(func() []string {
			pods = managerPods()
			return pods
		}, 120*time.Second, 2*time.Second).ShouldNot(BeEmpty())

		By(fmt.Sprintf("forwarding a local port to each of the %d manager pods", len(pods)))
		for _, pod := range pods {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).NotTo(HaveOccurred())
			local := listener.Addr().(*net.TCPAddr).Port
			Expect(listener.Close()).To(Succeed())
			cmd := exec.Command("kubectl", "port-forward", "-n", namespace,
				"pod/"+pod, strconv.Itoa(local)+":8080")
			cmd.Env = os.Environ()
			cmd.Stdout = io.Discard
			cmd.Stderr = GinkgoWriter
			Expect(cmd.Start()).To(Succeed())
			forwards = append(forwards, cmd)
			baseURLs = append(baseURLs, "https://127.0.0.1:"+strconv.Itoa(local))
		}
	})

	AfterAll(func() {
		for _, cmd := range forwards {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}
		_, _ = utils.Run(exec.Command("kubectl", "delete", "clusterrolebinding", metricsScrapeBinding,
			"--ignore-not-found=true"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", metricsTestNamespace, "--ignore-not-found=true"))
	})

	It("exposes the fleet, the split share and a TTL disable", func() {
		By("reading the TTL disable counter before any experiment of this spec expires")
		before := ttlDisables(scrape())

		By("creating one experiment per traffic mode, and one with a one-minute TTL")
		apply(experiment("experiment-dyn-m-none", "  traffic: none\n"))
		// The split is routed, and its share exported, only once a pod
		// is ready, so the pods run an image that k3s already holds.
		// ingress-nginx splits a host only when a production Ingress
		// serves it.
		apply(fmt.Sprintf(`
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  rules:
  - host: metrics-split.example.test
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: %[1]s
            port:
              number: 80
`, metricsProdName, metricsTestNamespace))
		apply(experiment("experiment-dyn-m-split", fmt.Sprintf(
			"  image: rancher/mirrored-pause:3.6\n  traffic: split\n  trafficPercent: %d\n"+
				"  host: metrics-split.example.test\n", metricsSplitPercent)))
		apply(experiment("experiment-dyn-m-all",
			"  traffic: all\n  baselineSelector:\n    app: "+metricsProdName+"\n"))
		apply(experiment("experiment-dyn-m-ttl", "  traffic: none\n  ttl: 1m\n"))

		By("scraping until one pod, the leader, exports every experiment with its traffic mode")
		Eventually(func(g Gomega) {
			info, pods := exporting(fleetSamples(scrape(), "expo_experiment_info", nil))
			g.Expect(pods).To(Equal(1), "exactly one replica exports the fleet")
			traffic := map[string]string{}
			for _, s := range info {
				g.Expect(s.value).To(Equal(1.0), "info series are valued 1")
				traffic[s.labels["experiment"]] = s.labels["traffic"]
			}
			g.Expect(traffic).To(Equal(map[string]string{
				"experiment-dyn-m-none":  "none",
				"experiment-dyn-m-split": "split",
				"experiment-dyn-m-all":   "all",
				"experiment-dyn-m-ttl":   "none",
			}))
		}, 120*time.Second, 3*time.Second).Should(Succeed())

		By("waiting until the split experiment is routed, which needs a ready pod")
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "get", "experiment", "experiment-dyn-m-split",
				"-n", metricsTestNamespace, "-o", "jsonpath={.status.trafficServing}"))
			return strings.TrimSpace(out)
		}, 120*time.Second, 2*time.Second).Should(Equal(fmt.Sprintf("%d%%", metricsSplitPercent)))

		By("checking that only the split experiment has a traffic share")
		percent, _ := exporting(fleetSamples(scrape(), "expo_experiment_traffic_percent", nil))
		Expect(percent).To(HaveLen(1), "%v", percent)
		Expect(percent[0].labels["experiment"]).To(Equal("experiment-dyn-m-split"))
		Expect(percent[0].value).To(Equal(float64(metricsSplitPercent)))

		By("checking that the pod gauges report the desired replica count")
		Eventually(func(g Gomega) {
			desired, _ := exporting(fleetSamples(scrape(), "expo_experiment_pods_desired",
				map[string]string{"experiment": "experiment-dyn-m-none"}))
			g.Expect(desired).To(HaveLen(1))
			g.Expect(desired[0].value).To(Equal(1.0))
		}, 120*time.Second, 3*time.Second).Should(Succeed())

		By("waiting for the TTL to disable its experiment")
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "get", "experiment", "experiment-dyn-m-ttl",
				"-n", metricsTestNamespace, "-o", "jsonpath={.status.phase}"))
			return strings.TrimSpace(out)
		}, 180*time.Second, 5*time.Second).Should(Equal("Disabled"))

		By("checking that the TTL disable counter went up")
		Eventually(func() float64 {
			return ttlDisables(scrape())
		}, 60*time.Second, 3*time.Second).Should(BeNumerically(">=", before+1))
	})

	It("drops every series of a deleted experiment", func() {
		_, err := utils.Run(exec.Command("kubectl", "delete", "experiments", "--all",
			"-n", metricsTestNamespace, "--wait=true", "--timeout=120s"))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func(g Gomega) {
			scrapes := scrape()
			for _, name := range []string{"expo_experiment_info", "expo_experiment_condition",
				"expo_experiment_traffic_percent", "expo_experiment_pods_ready", "expo_experiment_pods_desired"} {
				left, _ := exporting(fleetSamples(scrapes, name, nil))
				g.Expect(left).To(BeEmpty(), name)
			}
		}, 60*time.Second, 3*time.Second).Should(Succeed())
	})
})
