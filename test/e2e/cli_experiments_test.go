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
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	expcmd "github.com/saleyn/expo/cmd/exp/cmd"
	"github.com/saleyn/expo/test/utils"
)

const (
	cliTestNamespace  = "exp-cli-test"
	cliTestExperiment = "experiment-dyn-cli-test"
	cliTestHost       = "cli-test.example.com"
)

// runExpCLI runs the expo command tree against the cluster in KUBECONFIG and
// returns its output.
func runExpCLI(args ...string) (string, error) {
	root := expcmd.NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	root.SilenceUsage = true
	err := root.Execute()
	return out.String(), err
}

// kubectlGet reads one field of the test experiment with a kubectl jsonpath
// expression.
func kubectlGet(jsonpath string) string {
	cmd := exec.Command("kubectl", "get", "experiment", cliTestExperiment,
		"-n", cliTestNamespace, "-o", "jsonpath="+jsonpath)
	out, err := utils.Run(cmd)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return strings.TrimSpace(out)
}

var _ = Describe("expo CLI against k3d", Ordered, func() {
	BeforeAll(func() {
		By("creating the CLI test namespace and experiment")
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", cliTestNamespace))
		Expect(err).NotTo(HaveOccurred())

		manifest := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/cli-test
  workloadType: Deployment
  replicas: 1
  traffic: none
  enabled: true
  host: %s
`, cliTestExperiment, cliTestNamespace, cliTestHost)
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(manifest)
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		By("deleting the CLI test namespace")
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", cliTestNamespace, "--ignore-not-found=true", "--wait=false"))
	})

	It("lists the experiment in its namespace", func() {
		Eventually(func() string {
			out, err := runExpCLI("list", "-n", cliTestNamespace)
			Expect(err).NotTo(HaveOccurred())
			return out
		}, 2*time.Minute, 2*time.Second).Should(ContainSubstring(cliTestExperiment))
	})

	It("prints the experiment as JSON", func() {
		out, err := runExpCLI("get", cliTestExperiment, "-n", cliTestNamespace, "-o", "json")
		Expect(err).NotTo(HaveOccurred())

		var exp struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		Expect(json.Unmarshal([]byte(out), &exp)).To(Succeed())
		Expect(exp.Metadata.Name).To(Equal(cliTestExperiment))
	})

	It("reports a missing experiment as an error", func() {
		_, err := runExpCLI("get", "experiment-dyn-missing", "-n", cliTestNamespace)
		Expect(err).To(HaveOccurred())
	})

	It("sets split traffic on the cluster", func() {
		_, err := runExpCLI("set-traffic", cliTestExperiment, "-n", cliTestNamespace,
			"--mode", "split", "--percent", "30")
		Expect(err).NotTo(HaveOccurred())

		Eventually(func() string { return kubectlGet("{.spec.traffic}") }, time.Minute, time.Second).
			Should(Equal("split"))
		Expect(kubectlGet("{.spec.trafficPercent}")).To(Equal("30"))
	})

	It("rejects an invalid traffic mode without changing the cluster", func() {
		_, err := runExpCLI("set-traffic", cliTestExperiment, "-n", cliTestNamespace, "--mode", "bogus")
		Expect(err).To(HaveOccurred())
		Expect(kubectlGet("{.spec.traffic}")).To(Equal("split"))
	})

	It("disables the experiment and the controller marks it Disabled", func() {
		_, err := runExpCLI("disable", cliTestExperiment, "-n", cliTestNamespace, "--force")
		Expect(err).NotTo(HaveOccurred())

		Expect(kubectlGet("{.spec.enabled}")).To(Equal("false"))
		Eventually(func() string { return kubectlGet("{.status.phase}") }, 2*time.Minute, 2*time.Second).
			Should(Equal("Disabled"))
	})
})
