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
	"crypto/md5"
	"encoding/binary"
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

// These specs run the documented example of an external router: OpenResty reads
// a field of a JSON body, and takes the share from the experiment Service. They
// send real requests to it and count which pods answer. They have a namespace
// of their own and need no ingress controller.
const (
	externalNamespace = "external-router-test"
	externalHost      = "external.example.test"
	externalProd      = "external-prod"
	externalExp       = "external-exp"
	externalByHand    = "external-by-hand"
	externalExample   = "examples/external-router/router.yaml"

	// The number of user IDs in a sample. A share of 10% has a standard
	// deviation of 1%, and one of 20% has 1.3%. The IDs are fixed and so is the
	// hash, so a sample that passes once passes always.
	externalUsers = 1000
)

var _ = Describe("External router", Ordered, func() {
	var (
		portForward *exec.Cmd
		baseURL     string
		httpClient  = &http.Client{Timeout: 5 * time.Second}
	)

	kubectl := func(args ...string) string {
		GinkgoHelper()
		out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", externalNamespace}, args...)...))
		Expect(err).NotTo(HaveOccurred())
		return strings.TrimSpace(out)
	}
	apply := func(yaml string) {
		GinkgoHelper()
		cmd := exec.Command("kubectl", "apply", "-n", externalNamespace, "-f", "-")
		cmd.Stdin = strings.NewReader(yaml)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	}
	// ask sends one request and returns the name of the Deployment that
	// answered, or "failed".
	ask := func(method, body string) string {
		req, err := http.NewRequest(method, baseURL+"/hostname", strings.NewReader(body))
		if err != nil {
			return "failed"
		}
		req.Host = externalHost
		resp, err := httpClient.Do(req)
		if err != nil {
			return "failed"
		}
		answer, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			return "failed"
		}
		for _, name := range []string{externalProd, externalExp, externalByHand} {
			if strings.HasPrefix(string(answer), name+"-") {
				return name
			}
		}
		return "other"
	}
	// sides returns which Deployment answers each of n users, and the counts.
	sides := func(n int) (map[int]string, map[string]int) {
		byUser, counts := map[int]string{}, map[string]int{}
		for user := range n {
			byUser[user] = ask(http.MethodPost, fmt.Sprintf(`{"userId": "user-%d", "items": [1, 2]}`, user))
			counts[byUser[user]]++
		}
		return byUser, counts
	}
	published := func(service string) string {
		GinkgoHelper()
		return kubectl("get", "service", service, "-o",
			`jsonpath={.metadata.annotations.expo\.aleynikov\.org/traffic-percent}`)
	}
	reason := func() string {
		out, _ := utils.Run(exec.Command("kubectl", "get", "experiment", externalExp, "-n", externalNamespace,
			"-o", `jsonpath={.status.conditions[?(@.type=="TrafficRouted")].reason}`))
		return strings.TrimSpace(out)
	}
	// waitForShare waits until every one of 200 users is on the side that the
	// hash of the example gives at this share, when name is the only experiment
	// on the host. A count alone would accept the share before the change.
	waitForShare := func(name string, percent uint32) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			byUser, counts := sides(200)
			for user, side := range byUser {
				hash := md5.Sum(fmt.Appendf(nil, "user-%d", user))
				want := externalProd
				if binary.BigEndian.Uint32(hash[:4])%100 < percent {
					want = name
				}
				g.Expect(side).To(Equal(want), "user %d, all: %v", user, counts)
			}
		}, 60*time.Second, time.Second).Should(Succeed())
	}

	BeforeAll(func() {
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", externalNamespace))
		Expect(err).NotTo(HaveOccurred())

		By("deploying the production app and the example router")
		apply(backendYAML(externalProd, externalNamespace))
		dir, err := utils.GetProjectDir()
		Expect(err).NotTo(HaveOccurred())
		example, err := os.ReadFile(dir + "/" + externalExample)
		Expect(err).NotTo(HaveOccurred())
		router := strings.NewReplacer("api.example.com", externalHost,
			"checkout.production.svc", externalProd+"."+externalNamespace+".svc").Replace(string(example))
		Expect(router).To(ContainSubstring("value: " + externalHost))
		Expect(router).To(ContainSubstring(externalProd + "." + externalNamespace))
		apply(router)
		kubectl("rollout", "status", "deployment/"+externalProd, "--timeout=300s")
		kubectl("rollout", "status", "deployment/body-router", "--timeout=300s")

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		port := listener.Addr().(*net.TCPAddr).Port
		Expect(listener.Close()).To(Succeed())
		portForward = exec.Command("kubectl", "port-forward", "-n", externalNamespace,
			"svc/body-router", strconv.Itoa(port)+":80")
		portForward.Env = os.Environ()
		portForward.Stdout = io.Discard
		portForward.Stderr = GinkgoWriter
		Expect(portForward.Start()).To(Succeed())
		baseURL = "http://127.0.0.1:" + strconv.Itoa(port)
		Eventually(func() int {
			_, counts := sides(20)
			return counts[externalProd]
		}, 60*time.Second, time.Second).Should(Equal(20))
	})

	AfterAll(func() {
		if portForward != nil && portForward.Process != nil {
			_ = portForward.Process.Kill()
			_ = portForward.Wait()
		}
		// The deletion of a serving experiment takes the drain time.
		_, _ = utils.Run(exec.Command("kubectl", "delete", "experiments", "--all", "-n", externalNamespace, "--timeout=90s"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", externalNamespace,
			"--ignore-not-found=true", "--timeout=180s"))
	})

	It("should divide requests by a field of the body, by the published share", func() {
		apply(fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: split
  trafficPercent: 10
  router: external
  host: %s
  baselineSelector:
    app: %s
`, externalExp, externalHost, externalProd))
		Eventually(reason, 300*time.Second, 2*time.Second).Should(Equal("Delegated"))
		Expect(published(externalExp + "-svc")).To(Equal("10"))
		Expect(kubectl("get", "ingress", "-o", "name")).To(BeEmpty())
		waitForShare(externalExp, 10)

		before, counts := sides(externalUsers)
		_, _ = fmt.Fprintf(GinkgoWriter, "External router at 10%%: %v\n", counts)
		Expect(counts[externalExp]).To(BeNumerically("~", externalUsers/10, 40), "%v", counts)
		Expect(counts[externalExp]+counts[externalProd]).To(Equal(externalUsers), "%v", counts)
		again, _ := sides(externalUsers)
		Expect(again).To(Equal(before), "a user changed sides")
		Expect(ask(http.MethodGet, "")).To(Equal(externalProd), "a request without the field")

		By("raising the share, which moves nobody back to production")
		kubectl("patch", "experiment", externalExp, "--type=merge", "-p", `{"spec":{"trafficPercent":20}}`)
		waitForShare(externalExp, 20)
		after, counts := sides(externalUsers)
		Expect(counts[externalExp]).To(BeNumerically("~", externalUsers/5, 50), "%v", counts)
		for user, side := range before {
			if side == externalExp {
				Expect(after[user]).To(Equal(externalExp), "user %d left the experiment", user)
			}
		}
	})

	It("should fail no request while the experiment is disabled", func() {
		kubectl("patch", "experiment", externalExp, "--type=merge", "-p", `{"spec":{"enabled":false}}`)
		start, sent := time.Now(), 0
		kept := false
		for time.Since(start) < 50*time.Second {
			// At most 200 requests per second. The example opens a connection
			// for each one, and a closed one holds its port for a minute, so
			// a fast machine would use up the 28,000 ports of the router.
			next := time.Now().Add(500 * time.Millisecond)
			_, counts := sides(100)
			sent += 100
			Expect(counts["failed"]+counts["other"]).To(BeZero(), "after %s: %v", time.Since(start), counts)
			if since := time.Since(start); since > 15*time.Second && since < 25*time.Second {
				kept = kubectl("get", "deployment", externalExp, "--ignore-not-found", "-o", "name") != ""
				Expect(kept).To(BeTrue(), "the pods are gone after %s", since)
				Expect(published(externalExp + "-svc")).To(Equal("0"))
			}
			time.Sleep(time.Until(next))
		}
		Expect(kept).To(BeTrue(), "nothing was checked during the drain time")
		_, _ = fmt.Fprintf(GinkgoWriter, "%d requests during the drain, none failed\n", sent)
		Expect(kubectl("get", "deployment,service", externalExp, externalExp+"-svc", "--ignore-not-found", "-o", "name")).
			To(BeEmpty())
		_, counts := sides(200)
		Expect(counts[externalProd]).To(Equal(200), "%v", counts)
	})

	// Expo would create a deleted Service again, so this one is marked by hand.
	It("should send everything to production without a valid share or a Service", func() {
		apply(backendYAML(externalByHand, externalNamespace))
		kubectl("rollout", "status", "deployment/"+externalByHand, "--timeout=300s")
		kubectl("annotate", "service", externalByHand, "expo.aleynikov.org/host="+externalHost,
			"expo.aleynikov.org/traffic-percent=50")
		kubectl("label", "service", externalByHand, "expo.aleynikov.org/router=external")
		waitForShare(externalByHand, 50)

		for _, share := range []string{"abc", "101", "-5"} {
			kubectl("annotate", "service", externalByHand, "--overwrite", "expo.aleynikov.org/traffic-percent="+share)
			Eventually(func() int {
				_, counts := sides(100)
				return counts[externalProd]
			}, 20*time.Second, time.Second).Should(Equal(100), "share %s", share)
			kubectl("annotate", "service", externalByHand, "--overwrite", "expo.aleynikov.org/traffic-percent=50")
			waitForShare(externalByHand, 50)
		}

		kubectl("delete", "service", externalByHand)
		Eventually(func() int {
			_, counts := sides(100)
			return counts[externalProd]
		}, 30*time.Second, time.Second).Should(Equal(100))
	})
})
