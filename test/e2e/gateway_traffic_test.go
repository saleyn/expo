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

	It("should let a request choose an experiment or production by name", func() {
		const (
			first  = "experiment-dyn-gw-first"
			second = "experiment-dyn-gw-second"
		)
		// The first has a match block with both kinds of rule: a name must win
		// over an exact header rule and over a regular expression.
		By("creating two experiments on one host that allow a choice, and one that does not")
		for name, extra := range map[string]string{
			first: "trafficPercent: 20\n  selectByHeader: true\n  match:\n    header:\n      name: X-Beta\n" +
				"      value: \"yes\"\n    cookie: exp-beta",
			second:                   "trafficPercent: 0\n  selectByHeader: true",
			"experiment-dyn-gw-shut": "trafficPercent: 0",
		} {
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
  host: %s
  baselineSelector:
    app: %s
  %s
`, name, trafficNamespace, trafficHost, trafficProdName, extra))
		}
		for _, name := range []string{first, second, "experiment-dyn-gw-shut"} {
			waitForExperimentDeployment(name)
		}

		choose := func(name string, more ...func(*http.Request)) func(*http.Request) {
			return func(r *http.Request) {
				if name != "" {
					r.Header.Set("X-Expo-Experiment", name)
				}
				for _, f := range more {
					f(r)
				}
			}
		}
		withBeta := func(r *http.Request) { r.Header.Set("X-Beta", "yes") }
		withCookie := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "exp-beta", Value: "always"}) }
		servedBy := func(decorate func(*http.Request)) string {
			GinkgoHelper()
			req, err := http.NewRequest(http.MethodGet, baseURL+"/hostname", nil)
			Expect(err).NotTo(HaveOccurred())
			req.Host = trafficHost
			decorate(req)
			resp, err := httpClient.Do(req)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = resp.Body.Close() }()
			return resp.Header.Get("X-Expo-Served-By")
		}

		By("checking that a name reaches its experiment")
		for _, name := range []string{first, second} {
			Eventually(func(g Gomega) {
				c := sample(50, name, choose(name))
				g.Expect(c.exp).To(Equal(50), c.String())
			}, 120*time.Second, 2*time.Second).Should(Succeed())
			short := choose(strings.TrimPrefix(name, "experiment-dyn-"))
			c := sample(50, name, short)
			Expect(c.exp).To(Equal(50), c.String())
			Expect(servedBy(short)).To(Equal(name))
		}

		By("checking that the name wins over the match rules of the other experiment")
		for _, match := range []func(*http.Request){withBeta, withCookie} {
			c := sample(50, first, match)
			Expect(c.exp).To(Equal(50), c.String())
			c = sample(50, second, choose("gw-second", match))
			Expect(c.exp).To(Equal(50), c.String())
			c = sample(50, first, choose("production", match))
			Expect(c.prod).To(Equal(50), c.String())
		}

		By("checking that production can be chosen on a weighted host")
		c := sample(200, first, choose("production"))
		Expect(c.prod).To(Equal(200), c.String())
		Expect(servedBy(choose("production"))).To(Equal("production"))

		By("checking that an unknown name, and one that did not opt in, follow the weights")
		for _, name := range []string{"typo", "gw-shut"} {
			Expect(servedBy(choose(name))).To(BeEmpty())
			c := sample(300, first, choose(name))
			Expect(c.failed+c.other).To(BeZero(), c.String())
			Expect(c.expShare()).To(And(BeNumerically(">", 0.08), BeNumerically("<", 0.35)), c.String())
		}

		By("deleting the experiments and checking that the route is restored")
		kubectl("delete", "experiment", first, second, "experiment-dyn-gw-shut", "-n", trafficNamespace)
		expectRestored(first)
	})

	It("should keep each user on one side with the edge filter", func() {
		const (
			expName  = "experiment-dyn-gw-sticky"
			chart    = "charts/expo-edge-buckets"
			release  = "edge-buckets"
			users    = 300
			annotate = "expo.aleynikov.org/edge-buckets"
		)
		helm := func(args ...string) (string, error) {
			return utils.Run(exec.Command("helm", append(args, "--namespace", trafficNamespace)...))
		}
		// ask sends one request and returns the body and the cookies set.
		ask := func(path string, decorate func(*http.Request)) (string, []*http.Cookie) {
			GinkgoHelper()
			req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
			Expect(err).NotTo(HaveOccurred())
			req.Host = trafficHost
			if decorate != nil {
				decorate(req)
			}
			resp, err := httpClient.Do(req)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.StatusCode).To(Equal(http.StatusOK), string(body))
			return strings.TrimSpace(string(body)), resp.Cookies()
		}
		// The test app returns a request header that it received.
		const bucketPath = "/header?key=X-Expo-Bucket"
		onExperiment := func(decorate func(*http.Request)) bool {
			GinkgoHelper()
			host, _ := ask("/hostname", decorate)
			return strings.HasPrefix(host, expName+"-")
		}
		withID := func(id string) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("X-User-Id", id) }
		}
		user := func(i int) func(*http.Request) { return withID(fmt.Sprintf("user%d@example.com", i)) }
		// sides returns who of the users is on the experiment, after checking
		// that it is exactly those whose bucket the status lists.
		sides := func() []bool {
			GinkgoHelper()
			owned := map[string]bool{}
			for _, b := range strings.Fields(kubectl("get", "experiment", expName, "-n", trafficNamespace,
				"-o", "jsonpath={.status.buckets[*]}")) {
				owned[fmt.Sprintf("%02s", b)] = true
			}
			result := make([]bool, users)
			for i := range result {
				bucket, _ := ask(bucketPath, user(i))
				Expect(bucket).To(MatchRegexp("^[0-9][0-9]$"))
				result[i] = onExperiment(user(i))
				Expect(result[i]).To(Equal(owned[bucket]), "user %d has bucket %s, owned are %v", i, bucket, owned)
			}
			return result
		}
		// waitForBuckets waits until the status lists count buckets, which the
		// controller writes after the route, and the proxy has loaded the rules.
		waitForBuckets := func(count int) {
			GinkgoHelper()
			Eventually(func() int {
				return len(strings.Fields(kubectl("get", "experiment", expName, "-n", trafficNamespace,
					"-o", "jsonpath={.status.buckets[*]}")))
			}, 60*time.Second, time.Second).Should(Equal(count))
			time.Sleep(3 * time.Second)
		}
		setPercent := func(percent int) {
			GinkgoHelper()
			kubectl("patch", "experiment", expName, "-n", trafficNamespace, "--type", "merge", "-p",
				fmt.Sprintf(`{"spec":{"trafficPercent":%d}}`, percent))
			waitForBuckets(percent)
		}

		By("checking that the chart does not install while Lua is off")
		apply(fmt.Sprintf(`
apiVersion: v1
kind: ConfigMap
metadata:
  name: lua-off
  namespace: %s
data:
  envoy-gateway.yaml: |
    apiVersion: gateway.envoyproxy.io/v1alpha1
    kind: EnvoyGateway
`, trafficNamespace))
		_, err := helm("install", release, chart, "--dry-run=server", "--set", "targetRefs[0].name="+trafficProdName,
			"--set", "envoyGateway.namespace="+trafficNamespace, "--set", "envoyGateway.configMap=lua-off")
		Expect(err).To(MatchError(ContainSubstring("does not allow Lua")))

		By("installing the edge filter for the production route")
		_, err = helm("install", release, chart, "--set", "targetRefs[0].name="+trafficProdName)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _, _ = helm("uninstall", release, "--ignore-not-found") })
		Eventually(func(g Gomega) {
			bucket, _ := ask(bucketPath, user(0))
			g.Expect(bucket).To(HaveLen(2))
		}, 60*time.Second, time.Second).Should(Succeed())

		By("creating a sticky experiment, which waits for the route's annotation")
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
  trafficPercent: 10
  splitBy: user
  selectByHeader: true
  host: %s
  baselineSelector:
    app: %s
`, expName, trafficNamespace, trafficHost, trafficProdName))
		waitForExperimentDeployment(expName)
		Eventually(func() string {
			return kubectl("get", "experiment", expName, "-n", trafficNamespace, "-o",
				`jsonpath={.status.conditions[?(@.type=="TrafficRouted")].message}`)
		}, 60*time.Second, time.Second).Should(ContainSubstring(annotate))
		kubectl("annotate", "httproute", trafficProdName, "-n", trafficNamespace, annotate+"=true")
		Eventually(func(g Gomega) {
			g.Expect(onExperiment(func(r *http.Request) { r.Header.Set("X-Expo-Experiment", "gw-sticky") })).To(BeTrue())
		}, 120*time.Second, time.Second).Should(Succeed())

		By("checking that each user stays on the side of the bucket")
		waitForBuckets(10)
		atTen := sides()
		Expect(sides()).To(Equal(atTen), "a user changed sides")
		count := 0
		for _, on := range atTen {
			if on {
				count++
			}
		}
		Expect(count).To(And(BeNumerically(">", 0), BeNumerically("<", users/4)))
		lower, _ := ask(bucketPath, withID("bob@example.com"))
		mixed, _ := ask(bucketPath, withID("Bob@Example.com"))
		Expect(mixed).To(Equal(lower))

		By("raising the percentage: nobody leaves the experiment")
		setPercent(30)
		atThirty := sides()
		joined := 0
		for i := range atTen {
			Expect(atThirty[i] || !atTen[i]).To(BeTrue(), "user %d left the experiment", i)
			if atThirty[i] && !atTen[i] {
				joined++
			}
		}
		Expect(joined).To(BeNumerically(">", 0))

		By("lowering it again: the first users stay")
		setPercent(10)
		Expect(sides()).To(Equal(atTen))

		By("checking the cookie of a browser")
		pageLoad := func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "navigate") }
		visited := map[bool]bool{}
		for range 100 {
			host, cookies := ask("/hostname", pageLoad)
			Expect(cookies).To(HaveLen(1))
			c := cookies[0]
			Expect(c.Name).To(Equal("expo-bucket"))
			Expect(c.Secure && c.HttpOnly).To(BeTrue())
			on := strings.HasPrefix(host, expName+"-")
			visited[on] = true
			later := func(r *http.Request) {
				user(0)(r)
				r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			}
			Expect(onExperiment(later)).To(Equal(on), "the browser changed sides after it logged in")
			_, again := ask("/hostname", func(r *http.Request) { pageLoad(r); later(r) })
			Expect(again).To(BeEmpty(), "the cookie is set only once")
		}
		Expect(visited).To(HaveKey(false))

		By("checking that production serves clients without a bucket, and forged ones")
		owned := strings.Fields(kubectl("get", "experiment", expName, "-n", trafficNamespace,
			"-o", "jsonpath={.status.buckets[*]}"))[0]
		forged := fmt.Sprintf("%02s", owned)
		for _, decorate := range []func(*http.Request){nil,
			func(r *http.Request) { r.Header.Set("X-Expo-Bucket", forged) },
			func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "expo-bucket", Value: forged + "0"}) },
			func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: "expo-bucket", Value: forged})
				r.Header.Set("X-Expo-Experiment", "production")
			},
		} {
			c := sample(50, expName, decorate)
			Expect(c.prod).To(Equal(50), c.String())
		}

		By("deleting the experiment and the filter")
		kubectl("delete", "experiment", expName, "-n", trafficNamespace)
		expectRestored(expName)
		kubectl("annotate", "httproute", trafficProdName, "-n", trafficNamespace, annotate+"-")
		_, err = helm("uninstall", release)
		Expect(err).NotTo(HaveOccurred())
	})
})
