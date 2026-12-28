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

// The tag-propagation specs run on the gateway cluster (make test-k3d-gateway),
// where the controller runs with --traffic-backend=gateway and
// --group-edge-isolation. They check what the controller and the Gateway decide:
// the edge selects a share of clients and tags them, clients cannot set the tag
// themselves, and the internal route sends tagged requests to the group's
// variant and everything else to production.
//
// The chain spec runs entry and leaf variants through a small test app
// (test/images/propagator) that copies the baggage header and promotes the
// group into x-expo-group on each hop. The suite does not check real services.
const (
	tagNamespace       = "tag-test"
	tagClassName       = "expo-tag"
	tagEdgeGateway     = "expo-tag-edge"
	tagInternalGateway = "expo-tag-internal"
	tagGroup           = "tag-v1"
	tagEntryHost       = "tag-entry.example.test"
	tagLeafHost        = "tag-leaf.example.test"
	tagEntryProd       = "tag-entry-prod"
	tagLeafProd        = "tag-leaf-prod"
	tagEntryExp        = "tag-entry-exp"
	tagLeafExp         = "tag-leaf-exp"
	tagEdgeRouteSuffix = "-edge"
	tagIntRouteSuffix  = "-internal"
	tagSamples         = 1000
	// The two Gateways listen on different ports. Envoy Gateway exposes each one
	// as a LoadBalancer Service, and k3s's service load balancer assigns no
	// address to a second Service on a port that another one already holds, so
	// a Gateway on that port would never become Programmed.
	tagEdgePort     = 80
	tagInternalPort = 8081
	// tagPropagatorImage is the test app that forwards the carrier. The runner
	// builds and imports it on gateway runs (test/images/propagator).
	tagPropagatorImage = "localhost/expo-propagator:e2e"
)

// tagChain tallies the answers of requests that go through the entry service
// and on to the leaf. A chain answer names both variants, "<entry> -> <leaf>".
// exp and prod are answers that pair the experiment variants and the production
// variants. mixed is an answer that pairs them across, which a lost tag causes.
type tagChain struct {
	exp, prod, mixed, other, failed int
}

func (c tagChain) String() string {
	return fmt.Sprintf("exp=%d prod=%d mixed=%d other=%d failed=%d",
		c.exp, c.prod, c.mixed, c.other, c.failed)
}

// tagCounts tallies which pods answered: production pods are named <prod>-*,
// experiment pods <exp>-*.
type tagCounts struct {
	prod, exp, other, failed int
}

func (c tagCounts) total() int { return c.prod + c.exp + c.other + c.failed }

func (c tagCounts) expShare() float64 {
	if c.prod+c.exp == 0 {
		return 0
	}
	return float64(c.exp) / float64(c.prod+c.exp)
}

func (c tagCounts) String() string {
	return fmt.Sprintf("prod=%d exp=%d other=%d failed=%d (experiment share %.1f%%)",
		c.prod, c.exp, c.other, c.failed, 100*c.expShare())
}

// propagatorYAML is the Deployment and Service of the entry backend. It runs
// the propagating test app, which calls callURL with the Host header callHost.
func propagatorYAML(name, callURL, callHost string) string {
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
        imagePullPolicy: IfNotPresent
        env:
        - name: CALL_URL
          value: %[4]s
        - name: CALL_HOST
          value: %[5]s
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
`, name, tagNamespace, tagPropagatorImage, callURL, callHost)
}

// tagRouteYAML returns the production HTTPRoute of host on gateway. An edge
// route strips the inbound tag on every rule, as the controller requires; an
// internal route carries no filter. The routes allow the 50% that the
// experiments ask for.
func tagRouteYAML(name, role, gateway, host, backend string) string {
	strip := ""
	if role == "edge" {
		strip = `
    filters:
    - type: RequestHeaderModifier
      requestHeaderModifier:
        remove: [x-expo-group, baggage]`
	}
	return fmt.Sprintf(`
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: %[1]s
  namespace: %[2]s
  annotations:
    expo.aleynikov.org/tag-role: %[3]s
    expo.aleynikov.org/max-traffic-percent: "50"
spec:
  parentRefs:
  - name: %[4]s
  hostnames:
  - %[5]s
  rules:
  - matches:
    - path:
        type: PathPrefix
        value: /
    %[6]s
    backendRefs:
    - name: %[7]s
      port: 80
`, name, tagNamespace, role, gateway, host, strip, backend)
}

var _ = Describe("Tag propagation through Gateway API", Ordered, Label("gateway"), func() {
	var (
		edgeForward, internalForward *exec.Cmd
		edgeURL, internalURL         string
		httpClient                   = freshConnClient()
		origEdge, origInternal       = map[string]string{}, map[string]string{}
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
	routeField := func(name, jsonpath string) string {
		GinkgoHelper()
		return strings.TrimSpace(kubectl("get", "httproute", name, "-n", tagNamespace, "-o", "jsonpath="+jsonpath))
	}
	// forward opens a local port to the Envoy proxy of gateway and returns the
	// process and the base URL. The proxy service is found by its owning Gateway.
	proxyService := func(gateway string) string {
		GinkgoHelper()
		var service string
		Eventually(func(g Gomega) {
			out, err := utils.Run(exec.Command("kubectl", "get", "svc", "-n", envoyGatewayNS,
				"-l", "gateway.envoyproxy.io/owning-gateway-name="+gateway+
					",gateway.envoyproxy.io/owning-gateway-namespace="+tagNamespace,
				"-o", "jsonpath={.items[0].metadata.name}"))
			g.Expect(err).NotTo(HaveOccurred())
			service = strings.TrimSpace(out)
			g.Expect(service).NotTo(BeEmpty())
		}, 120*time.Second, 2*time.Second).Should(Succeed())
		return service
	}
	forward := func(gateway string, port int) (*exec.Cmd, string) {
		GinkgoHelper()
		service := proxyService(gateway)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		local := listener.Addr().(*net.TCPAddr).Port
		Expect(listener.Close()).To(Succeed())
		cmd := exec.Command("kubectl", "port-forward", "-n", envoyGatewayNS,
			"svc/"+service, strconv.Itoa(local)+":"+strconv.Itoa(port))
		cmd.Env = os.Environ()
		cmd.Stdout = io.Discard
		cmd.Stderr = GinkgoWriter
		Expect(cmd.Start()).To(Succeed())
		return cmd, "http://127.0.0.1:" + strconv.Itoa(local)
	}
	// sample sends n requests for host to baseURL and classifies each answer.
	sample := func(baseURL, host, prod, exp string, n int, decorate func(*http.Request)) tagCounts {
		GinkgoHelper()
		var c tagCounts
		for range n {
			req, err := http.NewRequest(http.MethodGet, baseURL+"/hostname", nil)
			Expect(err).NotTo(HaveOccurred())
			req.Host = host
			if decorate != nil {
				decorate(req)
			}
			resp, err := httpClient.Do(req)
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
			case strings.HasPrefix(name, prod+"-"):
				c.prod++
			case strings.HasPrefix(name, exp+"-"):
				c.exp++
			default:
				c.other++
			}
		}
		return c
	}
	tagged := func(r *http.Request) {
		r.Header.Set("x-expo-group", tagGroup)
		r.Header.Set("baggage", "expo.group="+tagGroup)
	}

	BeforeAll(func() {
		By("creating the namespace, the GatewayClass and the edge and internal Gateways")
		kubectl("create", "ns", tagNamespace)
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
  namespace: %[4]s
spec:
  gatewayClassName: %[1]s
  listeners:
  - name: http
    protocol: HTTP
    port: %[5]d
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: %[3]s
  namespace: %[4]s
spec:
  gatewayClassName: %[1]s
  listeners:
  - name: http
    protocol: HTTP
    port: %[6]d
`, tagClassName, tagEdgeGateway, tagInternalGateway, tagNamespace, tagEdgePort, tagInternalPort))

		By("deploying the leaf production backend")
		apply(prodBackendNamed(tagLeafProd))

		By("creating the edge and internal routes of both hosts")
		apply(tagRouteYAML(tagEntryProd+tagEdgeRouteSuffix, "edge", tagEdgeGateway, tagEntryHost, tagEntryProd))
		apply(tagRouteYAML(tagEntryProd+tagIntRouteSuffix, "internal", tagInternalGateway, tagEntryHost, tagEntryProd))
		apply(tagRouteYAML(tagLeafProd+tagEdgeRouteSuffix, "edge", tagEdgeGateway, tagLeafHost, tagLeafProd))
		apply(tagRouteYAML(tagLeafProd+tagIntRouteSuffix, "internal", tagInternalGateway, tagLeafHost, tagLeafProd))
		kubectl("rollout", "status", "-n", tagNamespace, "deployment/"+tagLeafProd, "--timeout=300s")
		kubectl("wait", "--for=condition=Programmed", "gateway/"+tagEdgeGateway, "-n", tagNamespace, "--timeout=300s")
		kubectl("wait", "--for=condition=Programmed", "gateway/"+tagInternalGateway, "-n", tagNamespace, "--timeout=300s")

		By("deploying the entry backend, which calls the leaf through the internal proxy")
		leafCallURL := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
			proxyService(tagInternalGateway), envoyGatewayNS, tagInternalPort)
		apply(propagatorYAML(tagEntryProd, leafCallURL, tagLeafHost))
		kubectl("rollout", "status", "-n", tagNamespace, "deployment/"+tagEntryProd, "--timeout=300s")
		for _, name := range []string{tagEntryProd + tagEdgeRouteSuffix, tagLeafProd + tagEdgeRouteSuffix} {
			origEdge[name] = routeField(name, "{.spec}")
		}
		for _, name := range []string{tagEntryProd + tagIntRouteSuffix, tagLeafProd + tagIntRouteSuffix} {
			origInternal[name] = routeField(name, "{.spec}")
		}

		By("creating one experiment per host, both in the group " + tagGroup + " at 50%")
		// The entry experiment runs the propagating app too, so its answer
		// carries the tag on to the leaf. The leaf runs the default image.
		entryExtra := fmt.Sprintf("  image: %s\n  config:\n    CALL_URL: %s\n    CALL_HOST: %s\n",
			tagPropagatorImage, leafCallURL, tagLeafHost)
		for _, e := range []struct{ name, host, prod, extra string }{
			{tagEntryExp, tagEntryHost, tagEntryProd, entryExtra},
			{tagLeafExp, tagLeafHost, tagLeafProd, ""},
		} {
			apply(fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: split
  trafficPercent: 50
  host: %[3]s
  experimentGroup: %[4]s
  baselineSelector:
    app: %[5]s
%[6]s`, e.name, tagNamespace, e.host, tagGroup, e.prod, e.extra))
		}
		waitForTagExperiments := func(names ...string) {
			for _, name := range names {
				Eventually(func(g Gomega) {
					out, err := utils.Run(exec.Command("kubectl", "rollout", "status", "-n", tagNamespace,
						"deployment/"+name, "--timeout=10s"))
					g.Expect(err).NotTo(HaveOccurred(), out)
				}, 300*time.Second, 5*time.Second).Should(Succeed())
			}
		}
		waitForTagExperiments(tagEntryExp, tagLeafExp)

		By("waiting until the edge routes carry the 50/50 split and the internal routes carry the tag rules")
		Eventually(func() string {
			return routeField(tagEntryProd+tagEdgeRouteSuffix, "{.spec.rules[0].backendRefs[*].weight}")
		}, 120*time.Second, 2*time.Second).Should(Equal("50 50"))
		Eventually(func() string {
			return routeField(tagLeafProd+tagEdgeRouteSuffix, "{.spec.rules[0].backendRefs[*].weight}")
		}, 120*time.Second, 2*time.Second).Should(Equal("50 50"))
		Eventually(func() int {
			// One first backend per rule: the production rule and the tag rule.
			return len(strings.Fields(routeField(tagLeafProd+tagIntRouteSuffix,
				"{.spec.rules[*].backendRefs[0].name}")))
		}, 120*time.Second, 2*time.Second).Should(Equal(2))

		By("forwarding local ports to the edge and internal proxies")
		edgeForward, edgeURL = forward(tagEdgeGateway, tagEdgePort)
		internalForward, internalURL = forward(tagInternalGateway, tagInternalPort)

		By("waiting for the entry host to answer through the edge proxy")
		// The split is already in place, so an answer may come from production or
		// from the variant. Only failures and unknown answers mean not ready.
		Eventually(func(g Gomega) {
			c := sample(edgeURL, tagEntryHost, tagEntryProd, tagEntryExp, 20, nil)
			g.Expect(c.prod+c.exp).To(Equal(20), c.String())
		}, 180*time.Second, 2*time.Second).Should(Succeed())
	})

	AfterAll(func() {
		for _, p := range []*exec.Cmd{edgeForward, internalForward} {
			if p != nil && p.Process != nil {
				_ = p.Process.Kill()
				_ = p.Wait()
			}
		}
		By("deleting the namespace and the GatewayClass")
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", tagNamespace,
			"--ignore-not-found=true", "--timeout=180s"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "gatewayclass", tagClassName,
			"--ignore-not-found=true", "--timeout=60s"))
	})

	It("selects the share at the edge, from the experiment's weight", func() {
		By("sending " + fmt.Sprint(tagSamples) + " fresh connections for " + tagEntryHost)
		Eventually(func(g Gomega) {
			c := sample(edgeURL, tagEntryHost, tagEntryProd, tagEntryExp, 100, nil)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.expShare()).To(BeNumerically(">=", 0.35), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
		got := sample(edgeURL, tagEntryHost, tagEntryProd, tagEntryExp, tagSamples, nil)
		_, _ = fmt.Fprintf(GinkgoWriter, "Edge sample for %s: %s\n", tagEntryHost, got)
		Expect(got.failed).To(BeZero(), got.String())
		Expect(got.other).To(BeZero(), got.String())
		Expect(got.expShare()).To(BeNumerically(">=", 0.4), got.String())
		Expect(got.expShare()).To(BeNumerically("<=", 0.6), got.String())
	})

	It("carries the tag from the edge through the entry to the leaf variant", func() {
		chain := func(n int) tagChain {
			GinkgoHelper()
			var c tagChain
			for range n {
				req, err := http.NewRequest(http.MethodGet, edgeURL+"/", nil)
				Expect(err).NotTo(HaveOccurred())
				req.Host = tagEntryHost
				resp, err := httpClient.Do(req)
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
				entry, leaf, paired := strings.Cut(strings.TrimSpace(string(body)), " -> ")
				switch {
				case !paired:
					c.other++
				case strings.HasPrefix(entry, tagEntryExp+"-") && strings.HasPrefix(leaf, tagLeafExp+"-"):
					c.exp++
				case strings.HasPrefix(entry, tagEntryProd+"-") && strings.HasPrefix(leaf, tagLeafProd+"-"):
					c.prod++
				default:
					c.mixed++
				}
			}
			return c
		}

		By("checking that the chain answers, and that every answer pairs the variants")
		Eventually(func(g Gomega) {
			c := chain(100)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.mixed).To(BeZero(), c.String())
			g.Expect(c.exp).To(BeNumerically(">", 0), c.String())
		}, 120*time.Second, 2*time.Second).Should(Succeed())

		By(fmt.Sprintf("sending %d chain requests through the edge", tagSamples))
		got := chain(tagSamples)
		_, _ = fmt.Fprintf(GinkgoWriter, "Chain sample for %s: %s\n", tagEntryHost, got)
		Expect(got.failed).To(BeZero(), got.String())
		Expect(got.other).To(BeZero(), got.String())
		// A selected request reaches the leaf experiment, and an unselected one
		// never does: a mixed answer means the tag was lost on the hop.
		Expect(got.mixed).To(BeZero(), got.String())
		share := float64(got.exp) / float64(got.exp+got.prod)
		Expect(share).To(BeNumerically(">=", 0.4), got.String())
		Expect(share).To(BeNumerically("<=", 0.6), got.String())
	})

	It("routes tagged requests on the internal route to the group's variant", func() {
		By("sending the carrier on requests to the internal route of " + tagLeafHost)
		Eventually(func(g Gomega) {
			c := sample(internalURL, tagLeafHost, tagLeafProd, tagLeafExp, 50, tagged)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.exp).To(Equal(50), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())

		By("checking that requests without the carrier reach production, the non-propagating hop")
		c := sample(internalURL, tagLeafHost, tagLeafProd, tagLeafExp, 200, nil)
		Expect(c.failed).To(BeZero(), c.String())
		Expect(c.prod).To(Equal(200), c.String())
	})

	It("does not let a client set the tag through the edge", func() {
		By("sending the tag from the client to " + tagLeafHost + " through the edge")
		Eventually(func(g Gomega) {
			c := sample(edgeURL, tagLeafHost, tagLeafProd, tagLeafExp, 100, tagged)
			g.Expect(c.failed).To(BeZero(), c.String())
			g.Expect(c.other).To(BeZero(), c.String())
		}, 90*time.Second, 2*time.Second).Should(Succeed())
		got := sample(edgeURL, tagLeafHost, tagLeafProd, tagLeafExp, tagSamples, tagged)
		_, _ = fmt.Fprintf(GinkgoWriter, "Forged-tag edge sample for %s: %s\n", tagLeafHost, got)
		Expect(got.failed).To(BeZero(), got.String())
		Expect(got.expShare()).To(BeNumerically(">=", 0.4), got.String())
		Expect(got.expShare()).To(BeNumerically("<=", 0.6), got.String())
	})

	It("removes the tag rules and restores both routes when the experiments are deleted", func() {
		By("deleting both experiments")
		kubectl("delete", "experiment", tagEntryExp, tagLeafExp, "-n", tagNamespace)

		By("checking that the edge routes match their specs from before the experiments")
		for name, orig := range origEdge {
			Eventually(func(g Gomega) {
				g.Expect(routeField(name, "{.spec}")).To(Equal(orig))
				g.Expect(routeField(name, `{.metadata.annotations.expo\.aleynikov\.org/split}`)).To(BeEmpty())
			}, 90*time.Second, 2*time.Second).Should(Succeed())
		}

		By("checking that the internal routes have only their production rules again")
		for name, orig := range origInternal {
			Eventually(func(g Gomega) {
				g.Expect(routeField(name, "{.spec}")).To(Equal(orig))
			}, 90*time.Second, 2*time.Second).Should(Succeed())
		}
	})
})

// prodBackendNamed is the production Deployment and Service of one tag host.
// Its pods answer /hostname with their own name, which the specs classify.
func prodBackendNamed(name string) string {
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
`, name, tagNamespace, agnhostImage)
}
