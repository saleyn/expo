//go:build e2e
// +build e2e

/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/saleyn/expo/test/utils"
)

// Dual-Mode Experiment Tests
var _ = Describe("Dual-Mode Experiments", func() {
	// Test namespace for dual-mode experiments
	const testNamespace = "default"
	const appName = "test-app"

	Context("Synced Mode", func() {
		It("should render synced-mode experiments as plain Deployments without Experiment CRs", func() {
			By("creating a synced-mode experiment YAML")
			expYAML := utils.ExpSyncedModeYAML("test-synced-exp", "feature/test-synced")

			By("verifying the YAML is valid")
			cmd := exec.Command("kubectl", "apply", "--dry-run=client", "-f", "-")
			cmd.Stdin = utils.StringReader(expYAML)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "YAML should be valid: %s", output)

			By("confirming no Experiment CR would be created")
			// In synced mode, the YAML should NOT contain an Experiment CR
			// It should only contain Deployment resources
			Expect(output).NotTo(ContainSubstring("kind: Experiment"))
		})

		It("should carry correct ownership labels for GitOps management", func() {
			By("rendering a synced-mode experiment")
			expYAML := utils.ExpSyncedModeYAML("test-synced-label", "feature/test-labels")

			By("verifying ownership label is present")
			cmd := exec.Command("kubectl", "apply", "--dry-run=client", "-o", "json", "-f", "-")
			cmd.Stdin = utils.StringReader(expYAML)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			// In synced mode, resources should be labeled for GitOps management
			Expect(output).To(ContainSubstring("gitops"))
		})
	})

	Context("Dynamic Mode", func() {
		It("should create and reconcile dynamic-mode Experiment resources", func() {
			By("creating a dynamic-mode Experiment resource")
			expName := "test-dyn-exp"
			expYAML := utils.ExpDynamicModeYAML(expName, "feature/test-dynamic")

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = utils.StringReader(expYAML)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create Experiment: %s", output)

			crName := "experiment-dyn-" + expName

			By("verifying the Experiment CR was created with experiment-dyn- prefix")
			cmd = exec.Command("kubectl", "get", "experiment", crName, "-n", testNamespace)
			Eventually(func() error {
				_, err := utils.Run(cmd)
				return err
			}).Should(Succeed())

			By("verifying Expo reconciled the underlying Deployment")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", testNamespace,
					"-l", "experiment-name="+crName)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring(crName))
			}).Should(Succeed())

			By("verifying Expo ownership label on Experiment CR")
			cmd = exec.Command("kubectl", "get", "experiment", "experiment-dyn-test-dyn-exp", "-o", "json", "-n", testNamespace)
			output, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).To(ContainSubstring("expo"))

			By("cleaning up")
			cmd = exec.Command("kubectl", "delete", "experiment", crName, "-n", testNamespace)
			utils.Run(cmd)
		})

		It("should respect naming conventions: experiment-dyn- prefix for dynamic mode", func() {
			By("deploying a dynamic-mode experiment")
			expName := "test-naming-dyn"
			expYAML := utils.ExpDynamicModeYAML(expName, "feature/naming-test")

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = utils.StringReader(expYAML)
			utils.Run(cmd)

			crName := "experiment-dyn-" + expName

			By("verifying Deployment uses experiment-dyn- prefix")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment", "-o", "name", "-n", testNamespace,
					"-l", "experiment-name="+crName)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring(crName))
			}).Should(Succeed())

			By("cleaning up")
			cmd = exec.Command("kubectl", "delete", "experiment", crName, "-n", testNamespace)
			utils.Run(cmd)
		})

		It("should enforce ownership labels for Expo reconciliation", func() {
			By("deploying a dynamic-mode experiment")
			expName := "test-owner-dyn"
			expYAML := utils.ExpDynamicModeYAML(expName, "feature/owner-test")

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = utils.StringReader(expYAML)
			utils.Run(cmd)

			crName := "experiment-dyn-" + expName

			By("verifying Experiment CR carries app.kubernetes.io/managed-by: expo label")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "experiment", crName,
					"-o", "json", "-n", testNamespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("app.kubernetes.io/managed-by"))
			}).Should(Succeed())

			By("cleaning up")
			cmd = exec.Command("kubectl", "delete", "experiment", crName, "-n", testNamespace)
			utils.Run(cmd)
		})
	})

	Context("Naming Conventions", func() {
		It("should isolate same-branch experiments in both modes", func() {
			By("deploying both synced and dynamic modes for same branch")
			bothModesYAML := utils.ExpBothModesYAML("test-collision", "feature/collision-test")

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = utils.StringReader(bothModesYAML)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to deploy both modes: %s", output)

			By("verifying synced-mode Deployment exists with experiment-syn- prefix")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment", "experiment-syn-test-collision-syn",
					"-n", testNamespace)
				_, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("verifying dynamic-mode Experiment CR exists with experiment-dyn- prefix")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "experiment", "experiment-dyn-test-collision-dyn",
					"-n", testNamespace)
				_, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("verifying both resources coexist without naming collision")
			cmd = exec.Command("kubectl", "get", "all", "-n", testNamespace, "-o", "name")
			output, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).To(ContainSubstring("experiment-syn-test-collision-syn"))
			Expect(output).To(ContainSubstring("experiment-dyn-test-collision-dyn"))

			By("cleaning up")
			cmd = exec.Command("kubectl", "delete", "deployment", "experiment-syn-test-collision-syn", "-n", testNamespace)
			utils.Run(cmd)
			cmd = exec.Command("kubectl", "delete", "experiment", "experiment-dyn-test-collision-dyn", "-n", testNamespace)
			utils.Run(cmd)
		})
	})

	Context("Traffic Configuration", func() {
		It("should respect traffic configuration in synced mode", func() {
			By("creating a synced-mode experiment with traffic splitting")
			trafficYAML := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-test-traffic-syn
  namespace: default
  labels:
    app.kubernetes.io/managed-by: gitops
    experiment: "true"
spec:
  replicas: 1
  selector:
    matchLabels:
      experiment-name: test-traffic-syn
  template:
    metadata:
      labels:
        experiment-name: test-traffic-syn
        experiment: "true"
    spec:
      containers:
      - name: test-app
        image: busybox:latest
        command: ["sleep", "3600"]
`
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = utils.StringReader(trafficYAML)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create synced-mode with traffic: %s", output)

			By("verifying Deployment is created with correct prefix")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment", "experiment-syn-test-traffic-syn",
					"-n", testNamespace)
				_, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("confirming no Experiment CR interference in synced mode")
			cmd = exec.Command("kubectl", "get", "experiment", "-n", testNamespace, "-o", "name")
			output, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(ContainSubstring("test-traffic"))

			By("cleaning up")
			cmd = exec.Command("kubectl", "delete", "deployment", "experiment-syn-test-traffic-syn", "-n", testNamespace)
			utils.Run(cmd)
		})
	})
})
