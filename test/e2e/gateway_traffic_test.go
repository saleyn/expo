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

// The gateway specs run only on a cluster whose controller uses
// --traffic-backend=gateway (make test-k3d-gateway). Envoy Gateway is installed
// by test/run-k3d-tests.sh before the controller, because the controller
// refuses to start on the gateway backend without the HTTPRoute kind.
const (
	gatewayClassName = "expo-e2e"
	gatewayName      = "expo-e2e"
	envoyGatewayNS   = "envoy-gateway-system"
)

var _ = Describe("Traffic distribution through Gateway API", Ordered, Label("gateway"), func() {
	var (
		portForward *exec.Cmd
		baseURL     string
		prodSpec    string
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
	routeField := func(jsonpath string) string {
		GinkgoHelper()
		return strings.TrimSpace(kubectl("get", "httproute", trafficProdName, "-n", trafficNamespace,
			"-o", "jsonpath="+jsonpath))
	}
	sample := func(n int, expName string, decorate func(*http.Request)) backendCounts {
		return sampleHost(httpClient, baseURL, n, expName, decorate)
	}
	// expectRestored waits until the production route is back to its spec from
	// before the experiment, without the split record, and production takes
	// every request.
	expectRestored := func(expName string) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			g.Expect(routeField("{.spec}")).To(Equal(prodSpec))
			g.Expect(routeField(`{.metadata.annotations.expo\.aleynikov\.org/split}`)).To(BeEmpty())
		}, 60*time.Second, 2*time.Second).Should(Succeed())
		Eventually(func(g Gomega) {
			c := sample(100, expName, nil)
			g.Expect(c.prod).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
	}

	BeforeAll(func() {
		By("creating the GatewayClass and Gateway")
		kubectl("create", "ns", trafficNamespace)
		apply(fmt.Sprintf(`
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: %[1]s
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: %[2]s
  namespace: %[3]s
spec:
  gatewayClassName: %[1]s
  listeners:
  - name: http
    protocol: HTTP
    port: 80
`, gatewayClassName, gatewayName, trafficNamespace))

		By("deploying the production backend, Service and HTTPRoute")
		apply(prodBackendYAML())
		apply(fmt.Sprintf(`
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: %[1]s
  namespace: %[2]s
  annotations:
    expo.aleynikov.org/max-traffic-percent: "50"
spec:
  parentRefs:
  - name: %[3]s
  hostnames:
  - %[4]s
  rules:
  - matches:
    - path:
        type: PathPrefix
        value: /
    backendRefs:
    - name: %[1]s
      port: 80
`, trafficProdName, trafficNamespace, gatewayName, trafficHost))
		kubectl("rollout", "status", "-n", trafficNamespace, "deployment/"+trafficProdName, "--timeout=300s")
		kubectl("wait", "--for=condition=Programmed", "gateway/"+gatewayName, "-n", trafficNamespace, "--timeout=300s")
		prodSpec = routeField("{.spec}")

		By("forwarding a local port to the Envoy proxy of the Gateway")
		var service string
		Eventually(func(g Gomega) {
			out, err := utils.Run(exec.Command("kubectl", "get", "svc", "-n", envoyGatewayNS,
				"-l", "gateway.envoyproxy.io/owning-gateway-name="+gatewayName+
					",gateway.envoyproxy.io/owning-gateway-namespace="+trafficNamespace,
				"-o", "jsonpath={.items[0].metadata.name}"))
			g.Expect(err).NotTo(HaveOccurred())
			service = strings.TrimSpace(out)
			g.Expect(service).NotTo(BeEmpty())
		}, 120*time.Second, 2*time.Second).Should(Succeed())
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		port := listener.Addr().(*net.TCPAddr).Port
		Expect(listener.Close()).To(Succeed())
		portForward = exec.Command("kubectl", "port-forward", "-n", envoyGatewayNS,
			"svc/"+service, strconv.Itoa(port)+":80")
		portForward.Env = os.Environ()
		// kubectl writes a line for every connection to stdout, which floods the log
		// under -ginkgo.v. Errors on stderr still reach the log.
		portForward.Stdout = io.Discard
		portForward.Stderr = GinkgoWriter
		Expect(portForward.Start()).To(Succeed())
		baseURL = "http://127.0.0.1:" + strconv.Itoa(port)

		By("waiting for the production route to answer")
		Eventually(func(g Gomega) {
			c := sample(20, "", nil)
			g.Expect(c.prod).To(Equal(20), c.String())
		}, 180*time.Second, 2*time.Second).Should(Succeed())
	})

	AfterAll(func() {
		if portForward != nil && portForward.Process != nil {
			_ = portForward.Process.Kill()
			_ = portForward.Wait()
		}
		By("deleting the traffic namespace and the GatewayClass")
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", trafficNamespace,
			"--ignore-not-found=true", "--timeout=180s"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "gatewayclass", gatewayClassName,
			"--ignore-not-found=true", "--timeout=60s"))
	})

	It("should weight the production route from the shared split experiment file and restore it", func() {
		By("applying " + splitExperimentFile + ", the same file the nginx backend runs")
		kubectl("apply", "-f", splitExperimentFile)
		waitForExperimentDeployment(splitExperimentName)

		By("checking the route's weights: production 80, experiment 20")
		Eventually(func() string {
			return routeField("{.spec.rules[0].backendRefs[*].weight}")
		}, 120*time.Second, 2*time.Second).Should(Equal("80 20"))
		Expect(routeField("{.spec.rules[0].backendRefs[1].name}")).To(Equal(splitExperimentName + "-svc"))
		Expect(kubectl("get", "experiment", splitExperimentName, "-n", trafficNamespace, "-o",
			`jsonpath={.status.conditions[?(@.type=="TrafficRouted")].message}`)).
			To(ContainSubstring("(backend: gateway)"))

		By("measuring 20% over fresh connections")
		measureShare(freshConnClient(), baseURL, splitExperimentName, 0.15, 0.25)

		By("raising the weight to 50% with a live patch")
		kubectl("patch", "experiment", splitExperimentName, "-n", trafficNamespace,
			"--type", "merge", "-p", `{"spec":{"trafficPercent":50}}`)
		Eventually(func() string {
			return routeField("{.spec.rules[0].backendRefs[*].weight}")
		}, 60*time.Second, 2*time.Second).Should(Equal("50 50"))
		measureShare(freshConnClient(), baseURL, splitExperimentName, 0.43, 0.57)

		By("disabling the experiment and checking that the route is restored")
		kubectl("patch", "experiment", splitExperimentName, "-n", trafficNamespace,
			"--type", "merge", "-p", `{"spec":{"enabled":false}}`)
		expectRestored(splitExperimentName)

		By("deleting the experiment")
		kubectl("delete", "-f", splitExperimentFile)
	})

	It("should pin requests that match the header or cookie to the experiment", func() {
		const expName = "gw-match-exp"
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
`, expName, trafficNamespace, trafficHost, trafficProdName))
		waitForExperimentDeployment(expName)

		withHeader := func(r *http.Request) { r.Header.Set("X-Experiment", "checkout-v2") }
		withCookie := func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "other", Value: "1"})
			r.AddCookie(&http.Cookie{Name: "exp-checkout", Value: "always"})
		}
		withOtherHeader := func(r *http.Request) { r.Header.Set("X-Experiment", "other") }
		withNeverCookie := func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "exp-checkout", Value: "never"})
		}

		By("checking that every request with the header reaches the experiment")
		Eventually(func(g Gomega) {
			c := sample(100, expName, withHeader)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.exp).To(Equal(100), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())

		By("checking that every request with the cookie set to always reaches the experiment")
		c := sample(100, expName, withCookie)
		Expect(c.failed).To(BeZero(), c.String())
		Expect(c.exp).To(Equal(100), c.String())

		By("checking that other requests stay on production at 0%")
		for _, decorate := range []func(*http.Request){nil, withOtherHeader, withNeverCookie} {
			c := sample(100, expName, decorate)
			Expect(c.failed).To(BeZero(), c.String())
			Expect(c.prod).To(Equal(100), c.String())
		}

		By("deleting the experiment and checking that the route is restored")
		kubectl("delete", "experiment", expName, "-n", trafficNamespace)
		expectRestored(expName)
	})
})
