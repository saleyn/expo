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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/saleyn/expo/test/utils"
)

// These specs check that several split experiments share one host: they send
// real requests through ingress-nginx and the splitter that Expo creates, and
// count which experiment's pods answer. They have a namespace, a production app
// and a host of their own, so they also run alone, with
// `make test-k3d-shared-host`.
const (
	sharedNamespace = "shared-host-test"
	sharedHostName  = "shared.example.test"
	sharedProd      = "shared-prod"
	sharedFive      = "share-five"
	sharedTen       = "share-ten"
	sharedThird     = "share-third"

	// At 2000 requests a share of 10% has a standard deviation of 0.7%, and
	// one of 5% has 0.5%. The bands below are at least four of them wide on
	// each side.
	sharedSamples = 2000
)

var _ = Describe("Shared canary host through ingress-nginx", Ordered, func() {
	var (
		portForward *exec.Cmd
		baseURL     string
		httpClient  = &http.Client{Timeout: 5 * time.Second}
	)

	kubectl := func(args ...string) string {
		GinkgoHelper()
		out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", sharedNamespace}, args...)...))
		Expect(err).NotTo(HaveOccurred())
		return strings.TrimSpace(out)
	}
	apply := func(yaml string) {
		GinkgoHelper()
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(yaml)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	}
	createExperiment := func(name string, percent int) {
		GinkgoHelper()
		apply(fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: split
  trafficPercent: %d
  host: %s
  baselineSelector:
    app: %s
`, name, sharedNamespace, percent, sharedHostName, sharedProd))
	}
	routedReason := func(name string) func() string {
		return func() string {
			out, err := utils.Run(exec.Command("kubectl", "get", "experiment", name, "-n", sharedNamespace,
				"-o", `jsonpath={.status.conditions[?(@.type=="TrafficRouted")].reason}`))
			if err != nil {
				return err.Error()
			}
			return strings.TrimSpace(out)
		}
	}
	// sample sends n requests and counts the answers by the Deployment of the
	// pod that gave them. Any failed request counts as "failed".
	sample := func(n int) map[string]int {
		counts := map[string]int{}
		for range n {
			req, err := http.NewRequest(http.MethodGet, baseURL+"/hostname", nil)
			if err != nil {
				counts["failed"]++
				continue
			}
			req.Host = sharedHostName
			resp, err := httpClient.Do(req)
			if err != nil {
				counts["failed"]++
				continue
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			from := "failed"
			if err == nil && resp.StatusCode == http.StatusOK {
				from = "other"
				for _, name := range []string{sharedProd, sharedFive, sharedTen, sharedThird} {
					if strings.HasPrefix(string(body), name+"-") {
						from = name
					}
				}
			}
			counts[from]++
		}
		return counts
	}
	// measure waits until every experiment in want answers and those not in it
	// do not, then checks the share of each in a full sample. The bands are
	// lowest and highest percentages.
	measure := func(want map[string][2]float64) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			got := sample(200)
			for _, name := range []string{sharedFive, sharedTen, sharedThird} {
				if _, ok := want[name]; ok {
					g.Expect(got[name]).NotTo(BeZero(), "%v", got)
				} else {
					g.Expect(got[name]).To(BeZero(), "%v", got)
				}
			}
			g.Expect(got["failed"]).To(BeZero(), "%v", got)
		}, 120*time.Second, 2*time.Second).Should(Succeed())

		got := sample(sharedSamples)
		_, _ = fmt.Fprintf(GinkgoWriter, "Shared host sample of %d requests: %v\n", sharedSamples, got)
		Expect(got["failed"]+got["other"]).To(BeZero(), "%v", got)
		for name, band := range want {
			share := 100 * float64(got[name]) / sharedSamples
			Expect(share).To(And(BeNumerically(">=", band[0]), BeNumerically("<=", band[1])), "%s in %v", name, got)
		}
	}

	// loadedCanaryWeights returns the canary weights that the running
	// ingress-nginx uses, which follow the Ingresses after a few seconds.
	loadedCanaryWeights := func() ([]int, error) {
		out, err := exec.Command("kubectl", "-n", "ingress-nginx", "exec", "deploy/ingress-nginx-controller",
			"--", "/dbg", "backends", "all").Output()
		if err != nil {
			return nil, err
		}
		var backends []struct {
			NoServer bool `json:"noServer"`
			Policy   struct {
				Weight int `json:"weight"`
			} `json:"trafficShapingPolicy"`
		}
		if err := json.Unmarshal(out, &backends); err != nil {
			return nil, err
		}
		var weights []int
		for _, b := range backends {
			if b.NoServer {
				weights = append(weights, b.Policy.Weight)
			}
		}
		return weights, nil
	}

	BeforeAll(func() {
		installIngressNginx()

		By("deploying the production app and its Ingress")
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", sharedNamespace))
		Expect(err).NotTo(HaveOccurred())
		apply(backendYAML(sharedProd, sharedNamespace))
		apply(fmt.Sprintf(`
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  ingressClassName: nginx
  rules:
  - host: %[3]s
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: %[1]s
            port:
              number: 80
`, sharedProd, sharedNamespace, sharedHostName))
		kubectl("rollout", "status", "deployment/"+sharedProd, "--timeout=300s")
		portForward, baseURL = forwardIngressNginx()
		Eventually(func() int { return sample(20)[sharedProd] }, 120*time.Second, 2*time.Second).Should(Equal(20))
	})

	AfterAll(func() {
		if portForward != nil && portForward.Process != nil {
			_ = portForward.Process.Kill()
			_ = portForward.Wait()
		}
		// The experiments go before the controller's webhook-guarded
		// Ingresses and the namespace, so that their finalizers run.
		_, _ = utils.Run(exec.Command("kubectl", "delete", "experiments", "--all", "-n", sharedNamespace, "--timeout=60s"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", sharedNamespace,
			"--ignore-not-found=true", "--timeout=180s"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "-f", ingressNginxManifest,
			"--ignore-not-found=true", "--timeout=180s"))
	})

	It("should divide the host's canary traffic between two experiments", func() {
		createExperiment(sharedFive, 5)
		Eventually(routedReason(sharedFive), 300*time.Second, 2*time.Second).Should(Equal("TrafficReady"))
		createExperiment(sharedTen, 10)
		Eventually(routedReason(sharedTen), 300*time.Second, 2*time.Second).Should(Equal("TrafficReady"))
		Eventually(routedReason(sharedFive), 60*time.Second, 2*time.Second).Should(Equal("TrafficReady"))

		By("checking that one canary Ingress sends 15% to the splitter")
		canary := kubectl("get", "ingress", "-l", "expo.aleynikov.org/split-host", "-o",
			`jsonpath={range .items[*]}{.metadata.annotations.nginx\.ingress\.kubernetes\.io/canary-weight} {end}`)
		Expect(canary).To(Equal("15"))
		Expect(strings.Fields(kubectl("get", "ingress", "-o", "name"))).To(HaveLen(2), "production and one canary")

		measure(map[string][2]float64{sharedFive: {3, 7}, sharedTen: {7, 13}})
	})

	It("should refuse a third experiment over the budget until the operator raises it", func() {
		createExperiment(sharedThird, 10)
		Eventually(routedReason(sharedThird), 300*time.Second, 2*time.Second).Should(Equal("HostBudgetExceeded"))
		Eventually(func() string {
			return kubectl("get", "events", "--field-selector", "reason=HostBudgetExceeded",
				"-o", "jsonpath={.items[*].involvedObject.name}")
		}, 30*time.Second, 2*time.Second).Should(ContainSubstring(sharedThird))
		measure(map[string][2]float64{sharedFive: {3, 7}, sharedTen: {7, 13}})

		By("raising the budget on the production Ingress")
		kubectl("annotate", "ingress", sharedProd, "expo.aleynikov.org/max-traffic-percent=25")
		Eventually(routedReason(sharedThird), 120*time.Second, 2*time.Second).Should(Equal("TrafficReady"))
		// The splitter knows the third experiment before the weight rises, so
		// an answer from it does not show that ingress-nginx has the new weight.
		Eventually(loadedCanaryWeights, 60*time.Second, time.Second).Should(Equal([]int{25}))
		measure(map[string][2]float64{sharedFive: {3, 7}, sharedTen: {7, 13}, sharedThird: {7, 13}})
	})

	It("should fail no request while an experiment leaves, and restore the direct canary for the last one", func() {
		kubectl("delete", "experiment", sharedThird, "--wait=false")
		failed := 0
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
			failed += sample(50)["failed"]
		}
		Expect(failed).To(BeZero(), "requests failed while the splitter rolled")
		measure(map[string][2]float64{sharedFive: {3, 7}, sharedTen: {7, 13}})

		kubectl("delete", "experiment", sharedFive)
		Eventually(func() string {
			return kubectl("get", "deployments,services,configmaps,ingresses", "-l", "expo.aleynikov.org/split-host", "-o", "name")
		}, 60*time.Second, 2*time.Second).Should(BeEmpty())
		measure(map[string][2]float64{sharedTen: {7, 13}})

		kubectl("delete", "experiment", sharedTen)
		measure(map[string][2]float64{})
	})
})
