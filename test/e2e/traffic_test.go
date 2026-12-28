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

// The traffic specs send real HTTP requests through ingress-nginx and count
// which pods answer, to check that Expo's canary Ingress and shared-pool labels
// divide traffic as configured. Every backend runs agnhost netexec, whose
// /hostname endpoint returns the pod name, so each response names its pod.
const (
	trafficNamespace     = "traffic-test"
	trafficHost          = "traffic.example.test"
	trafficProdName      = "traffic-prod"
	trafficCanaryExpName = "canary-exp"
	trafficPoolExpName   = "pool-exp"
	trafficMatchExpName  = "match-exp"
	ingressNginxManifest = "test/e2e/testdata/ingress-nginx-baremetal-v1.15.1.yaml"
	ingressNginxNS       = "ingress-nginx"
	agnhostImage         = "registry.k8s.io/e2e-test-images/agnhost:2.61"

	// A split sample of 1000 requests at weight p has a standard deviation of
	// sqrt(1000*p*(1-p)) requests, at most 1.6%; the bands below are about four
	// standard deviations wide on each side, so a correct split fails rarely.
	trafficSamples = 1000
)

// backendCounts tallies which pods answered a batch of requests.
type backendCounts struct {
	prod, exp, other, failed int
}

func (c backendCounts) total() int { return c.prod + c.exp + c.other + c.failed }

func (c backendCounts) expShare() float64 {
	if c.prod+c.exp == 0 {
		return 0
	}
	return float64(c.exp) / float64(c.prod+c.exp)
}

func (c backendCounts) String() string {
	return fmt.Sprintf("prod=%d exp=%d other=%d failed=%d (experiment share %.1f%%)",
		c.prod, c.exp, c.other, c.failed, 100*c.expShare())
}

// splitExperimentFile is one split experiment that both traffic backends run
// unchanged: the nginx and gateway specs apply this same file and measure the
// same share.
const (
	splitExperimentFile = "test/e2e/testdata/split-experiment.yaml"
	splitExperimentName = "split-exp"
)

// freshConnClient opens a new connection for every request, so each request is
// routed on its own and no connection reuse can bias a measured share.
func freshConnClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
}

// sampleHost sends n requests for trafficHost to baseURL and counts which pods
// answered: production pods are named traffic-prod-*, experiment pods
// <expName>-*. decorate, when set, adds headers or cookies to each request.
func sampleHost(client *http.Client, baseURL string, n int, expName string, decorate func(*http.Request)) backendCounts {
	GinkgoHelper()
	var c backendCounts
	for range n {
		req, err := http.NewRequest(http.MethodGet, baseURL+"/hostname", nil)
		Expect(err).NotTo(HaveOccurred())
		req.Host = trafficHost
		if decorate != nil {
			decorate(req)
		}
		resp, err := client.Do(req)
		if err != nil {
			c.failed++
			continue
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			c.failed++
			continue
		}
		switch name := strings.TrimSpace(string(body)); {
		case strings.HasPrefix(name, trafficProdName+"-"):
			c.prod++
		case expName != "" && strings.HasPrefix(name, expName+"-"):
			c.exp++
		default:
			c.other++
		}
	}
	return c
}

// measureShare waits until the experiment answers at all (the data plane picks
// up a routing change a few seconds after it), then takes a full sample and
// checks the experiment's share of it.
func measureShare(client *http.Client, baseURL, expName string, low, high float64) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		warm := sampleHost(client, baseURL, 100, expName, nil)
		g.Expect(warm.failed).To(BeZero(), warm.String())
		g.Expect(warm.expShare()).To(BeNumerically(">=", low), warm.String())
	}, 90*time.Second, 2*time.Second).Should(Succeed())

	got := sampleHost(client, baseURL, trafficSamples, expName, nil)
	_, _ = fmt.Fprintf(GinkgoWriter, "Traffic sample for %s: %s\n", expName, got)
	Expect(got.failed).To(BeZero(), got.String())
	Expect(got.other).To(BeZero(), got.String())
	Expect(got.total()).To(Equal(trafficSamples))
	Expect(got.expShare()).To(BeNumerically(">=", low), got.String())
	Expect(got.expShare()).To(BeNumerically("<=", high), got.String())
}

// prodBackendYAML is the production Deployment and Service that both traffic
// backends route to. Experiments copy its pod template through baselineSelector.
func prodBackendYAML() string { return backendYAML(trafficProdName, trafficNamespace) }

// backendYAML is a Deployment and Service of the pod that names itself.
func backendYAML(name, namespace string) string {
	return fmt.Sprintf(`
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
        ports:
        - containerPort: 8080
        readinessProbe:
          httpGet:
            path: /hostname
            port: 8080
---
apiVersion: v1
kind: Service
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  selector:
    app: %[1]s
  ports:
  - port: 80
    targetPort: 8080
`, name, namespace, agnhostImage)
}

// waitForExperimentDeployment waits until the experiment's Deployment rolls out.
func waitForExperimentDeployment(name string) {
	GinkgoHelper()
	Eventually(func() error {
		_, err := utils.Run(exec.Command("kubectl", "rollout", "status", "-n", trafficNamespace,
			"deployment/"+name, "--timeout=10s"))
		return err
	}, 300*time.Second, 5*time.Second).Should(Succeed())
}

// installIngressNginx installs ingress-nginx and makes it the default class.
func installIngressNginx() {
	GinkgoHelper()
	kubectl := func(args ...string) {
		GinkgoHelper()
		_, err := utils.Run(exec.Command("kubectl", args...))
		Expect(err).NotTo(HaveOccurred())
	}
	By("installing ingress-nginx")
	kubectl("apply", "-f", ingressNginxManifest)
	kubectl("rollout", "status", "-n", ingressNginxNS, "deployment/ingress-nginx-controller", "--timeout=300s")
	// The admission jobs set ttlSecondsAfterFinished: 0, so they are deleted as
	// soon as they finish and cannot be waited on by name. The patch job's result
	// is the webhook's CA bundle, which the API server needs before it accepts
	// Ingress changes (failurePolicy: Fail), so wait for that instead.
	Eventually(func() string {
		out, _ := utils.Run(exec.Command("kubectl", "get", "validatingwebhookconfiguration",
			"ingress-nginx-admission", "-o", "jsonpath={.webhooks[0].clientConfig.caBundle}"))
		return strings.TrimSpace(out)
	}, 300*time.Second, 2*time.Second).ShouldNot(BeEmpty(), "ingress-nginx admission CA bundle")
	// Expo's canary Ingress names no class, so nginx must be the default
	// class when the experiments below create theirs. The test clusters run
	// without Traefik, so no other class competes.
	kubectl("annotate", "ingressclass", "nginx", "--overwrite",
		"ingressclass.kubernetes.io/is-default-class=true")
}

// forwardIngressNginx forwards a local port to the ingress-nginx controller and
// returns the running command and the URL of the port.
func forwardIngressNginx() (*exec.Cmd, string) {
	GinkgoHelper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	port := listener.Addr().(*net.TCPAddr).Port
	Expect(listener.Close()).To(Succeed())
	portForward := exec.Command("kubectl", "port-forward", "-n", ingressNginxNS,
		"svc/ingress-nginx-controller", strconv.Itoa(port)+":80")
	portForward.Env = os.Environ()
	// kubectl writes a line for every connection to stdout, which floods the log
	// under -ginkgo.v. Errors on stderr still reach the log.
	portForward.Stdout = io.Discard
	portForward.Stderr = GinkgoWriter
	Expect(portForward.Start()).To(Succeed())
	return portForward, "http://127.0.0.1:" + strconv.Itoa(port)
}

var _ = Describe("Traffic distribution through ingress-nginx", Ordered, func() {
	var (
		portForward *exec.Cmd
		baseURL     string
		httpClient  = &http.Client{Timeout: 5 * time.Second}
	)

	kubectl := func(args ...string) string {
		GinkgoHelper()
		out, err := utils.Run(exec.Command("kubectl", args...))
		Expect(err).NotTo(HaveOccurred())
		return out
	}

	apply := func(yaml string) {
		GinkgoHelper()
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(yaml)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	}

	sampleWith := func(n int, expName string, decorate func(*http.Request)) backendCounts {
		return sampleHost(httpClient, baseURL, n, expName, decorate)
	}
	sample := func(n int, expName string) backendCounts {
		return sampleWith(n, expName, nil)
	}
	measure := func(expName string, low, high float64) {
		GinkgoHelper()
		measureShare(httpClient, baseURL, expName, low, high)
	}

	BeforeAll(func() {
		installIngressNginx()

		By("deploying the production backend, Service and Ingress")
		kubectl("create", "ns", trafficNamespace)
		apply(prodBackendYAML())
		apply(fmt.Sprintf(`
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: %[1]s
  namespace: %[2]s
  annotations:
    expo.aleynikov.org/max-traffic-percent: "50"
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
`, trafficProdName, trafficNamespace, trafficHost))
		kubectl("rollout", "status", "-n", trafficNamespace, "deployment/"+trafficProdName, "--timeout=300s")

		By("forwarding a local port to the ingress-nginx controller")
		portForward, baseURL = forwardIngressNginx()

		By("waiting for the production Ingress to answer")
		Eventually(func(g Gomega) {
			c := sample(20, "")
			g.Expect(c.prod).To(Equal(20), c.String())
		}, 120*time.Second, 2*time.Second).Should(Succeed())
	})

	AfterAll(func() {
		if portForward != nil && portForward.Process != nil {
			_ = portForward.Process.Kill()
			_ = portForward.Wait()
		}
		By("deleting the traffic namespace and ingress-nginx")
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", trafficNamespace,
			"--ignore-not-found=true", "--timeout=180s"))
		// Deleting the whole manifest also removes ingress-nginx's validating
		// webhook, which would otherwise reject every later Ingress change.
		_, _ = utils.Run(exec.Command("kubectl", "delete", "-f", ingressNginxManifest,
			"--ignore-not-found=true", "--timeout=180s"))
	})

	It("should route the shared split experiment file's weight over fresh connections", func() {
		By("applying " + splitExperimentFile + ", the same file the gateway backend runs")
		kubectl("apply", "-f", splitExperimentFile)
		waitForExperimentDeployment(splitExperimentName)

		By("measuring 20% over fresh connections")
		measureShare(freshConnClient(), baseURL, splitExperimentName, 0.15, 0.25)

		By("deleting the experiment")
		kubectl("delete", "-f", splitExperimentFile)
		Eventually(func(g Gomega) {
			c := sample(100, splitExperimentName)
			g.Expect(c.prod).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
	})

	It("should send the canary weight's share of requests to the experiment in split mode", func() {
		By("creating a split experiment at 20%")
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
  trafficPercent: 20
  host: %s
  baselineSelector:
    app: %s
`, trafficCanaryExpName, trafficNamespace, trafficHost, trafficProdName))
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "rollout", "status", "-n", trafficNamespace,
				"deployment/"+trafficCanaryExpName, "--timeout=10s"))
			return err
		}, 300*time.Second, 5*time.Second).Should(Succeed())

		By("measuring the split at 20%")
		measure(trafficCanaryExpName, 0.15, 0.25)

		By("raising the weight to 50% with a live patch")
		kubectl("patch", "experiment", trafficCanaryExpName, "-n", trafficNamespace,
			"--type", "merge", "-p", `{"spec":{"trafficPercent":50}}`)
		measure(trafficCanaryExpName, 0.43, 0.57)

		By("deleting the experiment and checking that production takes all traffic again")
		kubectl("delete", "experiment", trafficCanaryExpName, "-n", trafficNamespace)
		Eventually(func(g Gomega) {
			c := sample(100, trafficCanaryExpName)
			g.Expect(c.prod).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
	})

	It("should pin requests that match the header or cookie to the experiment in split mode", func() {
		By("creating a split experiment at 0% with a header and a cookie match")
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
  trafficPercent: 0
  host: %s
  match:
    header:
      name: X-Experiment
      value: checkout-v2
    cookie: exp-checkout
  baselineSelector:
    app: %s
`, trafficMatchExpName, trafficNamespace, trafficHost, trafficProdName))
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "rollout", "status", "-n", trafficNamespace,
				"deployment/"+trafficMatchExpName, "--timeout=10s"))
			return err
		}, 300*time.Second, 5*time.Second).Should(Succeed())

		withHeader := func(r *http.Request) { r.Header.Set("X-Experiment", "checkout-v2") }
		withCookie := func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "exp-checkout", Value: "always"})
		}
		withOtherHeader := func(r *http.Request) { r.Header.Set("X-Experiment", "other") }

		By("checking that every request with the header reaches the experiment")
		Eventually(func(g Gomega) {
			c := sampleWith(100, trafficMatchExpName, withHeader)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.exp).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())

		By("checking that every request with the cookie reaches the experiment")
		c := sampleWith(100, trafficMatchExpName, withCookie)
		Expect(c.failed).To(BeZero(), c.String())
		Expect(c.exp).To(Equal(100), c.String())

		By("checking that requests without a match, or with another header value, stay on production at 0%")
		for _, decorate := range []func(*http.Request){nil, withOtherHeader} {
			c := sampleWith(100, trafficMatchExpName, decorate)
			Expect(c.failed).To(BeZero(), c.String())
			Expect(c.prod).To(Equal(100), c.String())
		}

		By("deleting the experiment")
		kubectl("delete", "experiment", trafficMatchExpName, "-n", trafficNamespace)
	})

	It("should spread requests across production and experiment pods in all mode", func() {
		By("creating an all-mode experiment with 2 replicas next to 1 production pod")
		apply(fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 2
  traffic: all
  baselineSelector:
    app: %s
`, trafficPoolExpName, trafficNamespace, trafficProdName))
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "rollout", "status", "-n", trafficNamespace,
				"deployment/"+trafficPoolExpName, "--timeout=10s"))
			return err
		}, 300*time.Second, 5*time.Second).Should(Succeed())

		By("checking the reported share")
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "get", "experiment", trafficPoolExpName,
				"-n", trafficNamespace, "-o", "jsonpath={.status.trafficServing}"))
			return strings.TrimSpace(out)
		}, 60*time.Second, 2*time.Second).Should(Equal("67%"))

		// ingress-nginx balances each request round-robin over the Service's
		// endpoints, so 2 of the 3 pods should take close to two thirds.
		By("measuring the share of requests the experiment pods answer")
		measure(trafficPoolExpName, 0.60, 0.73)

		By("deleting the experiment and checking that production takes all traffic again")
		kubectl("delete", "experiment", trafficPoolExpName, "-n", trafficNamespace)
		Eventually(func(g Gomega) {
			c := sample(100, trafficPoolExpName)
			g.Expect(c.prod).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
	})
})
