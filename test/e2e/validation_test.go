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
	"fmt"
	"os/exec"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/saleyn/expo/test/utils"
)

var _ = Describe("Validation", Ordered, func() {
	const (
		testNamespace    = "validation-test"
		validExp         = "experiment-dyn-valid-test"
		invalidNameExp   = "invalid-naming-test"
		invalidClusterExp = "experiment-dyn-invalid-cluster"
	)

	BeforeAll(func() {
		By("creating test namespace")
		cmd := exec.Command("kubectl", "create", "ns", testNamespace)
		_, err := utils.Run(cmd)
		// Ignore error if namespace already exists
		_ = err
	})

	AfterAll(func() {
		By("cleaning up test namespace")
		cmd := exec.Command("kubectl", "delete", "ns", testNamespace)
		_, _ = utils.Run(cmd)
	})

	Context("Valid Experiment", func() {
		It("should have SpecValid=true after creation", func() {
			By("creating a valid experiment")
			expYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: "1h"
`, validExp, testNamespace)

			// Write YAML to temp file and apply
			tmpFile := fmt.Sprintf("/tmp/exp-%s.yaml", validExp)
			cmd := exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile, expYaml, tmpFile))
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create valid experiment")

			By("verifying SpecValid condition is true")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", validExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"SpecValid\")].status}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("True"), "SpecValid should be True")

			By("verifying ResourcesCreated condition becomes true")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", validExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"ResourcesCreated\")].status}")
				output, _ := utils.Run(cmd)
				return output
			}, 2*time.Minute, time.Second).Should(Equal("True"), "ResourcesCreated should be True")

			By("verifying TrafficRouted condition is true for none mode")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", validExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"TrafficRouted\")].status}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("True"), "TrafficRouted should be True for none mode")

			By("verifying Ready condition becomes true")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", validExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"Ready\")].status}")
				output, _ := utils.Run(cmd)
				return output
			}, 2*time.Minute, time.Second).Should(Equal("True"), "Ready should be True when all prerequisites met")
		})
	})

	Context("Invalid Naming Convention", func() {
		It("should be rejected at admission time", func() {
			By("attempting to create an experiment with invalid name")
			expYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test
  workloadType: Deployment
  traffic: none
`, invalidNameExp, testNamespace)

			tmpFile := fmt.Sprintf("/tmp/exp-%s.yaml", invalidNameExp)
			cmd := exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile, expYaml, tmpFile))
			_, err := utils.Run(cmd)

			By("verifying the creation was rejected")
			Expect(err).To(HaveOccurred(), "Expected creation to fail with invalid name")
			Expect(err.Error()).To(ContainSubstring("experiment-dyn-"), "Error should mention naming convention")
		})
	})

	Context("Invalid Cluster Targeting", func() {
		It("should have SpecValid=false with ClusterTargetingError", func() {
			By("creating an experiment targeting non-existent cluster")
			expYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test
  workloadType: Deployment
  traffic: none
  targetClusters:
  - nonexistent-cluster
  ttl: "1h"
`, invalidClusterExp, testNamespace)

			tmpFile := fmt.Sprintf("/tmp/exp-%s.yaml", invalidClusterExp)
			cmd := exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile, expYaml, tmpFile))
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Should accept experiment even with wrong cluster")

			By("verifying SpecValid=false with ClusterTargetingError reason")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", invalidClusterExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"SpecValid\")].reason}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("ClusterTargetingError"), "Should have ClusterTargetingError reason")

			By("verifying phase is Failed")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", invalidClusterExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.phase}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("Failed"), "Phase should be Failed")
		})
	})

	Context("Canary Conflict Detection", func() {
		It("should reject second split-mode experiment on same host", func() {
			const (
				host             = "conflict-test.example.com"
				firstExp         = "experiment-dyn-conflict-first"
				secondExp        = "experiment-dyn-conflict-second"
			)

			By("creating first split-mode experiment on host")
			firstYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test1
  workloadType: Deployment
  traffic: split
  trafficPercent: 10
  host: %s
  ttl: "1h"
`, firstExp, testNamespace, host)

			tmpFile := fmt.Sprintf("/tmp/exp-%s.yaml", firstExp)
			cmd := exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile, firstYaml, tmpFile))
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create first split experiment")

			By("creating second split-mode experiment on same host")
			secondYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test2
  workloadType: Deployment
  traffic: split
  trafficPercent: 10
  host: %s
  ttl: "1h"
`, secondExp, testNamespace, host)

			tmpFile2 := fmt.Sprintf("/tmp/exp-%s.yaml", secondExp)
			cmd = exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile2, secondYaml, tmpFile2))
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Should accept second experiment (conflict detected during reconciliation)")

			By("verifying second experiment has TrafficRouted=false with CanaryConflict reason")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", secondExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"TrafficRouted\")].reason}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("CanaryConflict"), "Should have CanaryConflict reason")
		})
	})

	Context("Baseline Selector Validation", func() {
		It("should fail when no pods match baseline selector", func() {
			const baselineExp = "experiment-dyn-baseline-test"

			By("creating experiment with baseline selector that won't match")
			expYaml := fmt.Sprintf(`apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: %s
  namespace: %s
spec:
  branch: feature/test
  workloadType: Deployment
  baselineSelector:
    app: nonexistent-pod
  traffic: none
  ttl: "1h"
`, baselineExp, testNamespace)

			tmpFile := fmt.Sprintf("/tmp/exp-%s.yaml", baselineExp)
			cmd := exec.Command("bash", "-c", fmt.Sprintf("cat > %s << 'EOF'\n%s\nEOF\nkubectl apply -f %s", tmpFile, expYaml, tmpFile))
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Should accept experiment")

			By("verifying SpecValid=false with BaselineSelectorError reason")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", baselineExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.conditions[?(@.type==\"SpecValid\")].reason}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("BaselineSelectorError"), "Should have BaselineSelectorError reason")

			By("verifying phase is Failed")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", baselineExp,
					"-n", testNamespace,
					"-o", "jsonpath={.status.phase}")
				output, _ := utils.Run(cmd)
				return output
			}, time.Minute, time.Second).Should(Equal("Failed"), "Phase should be Failed")
		})
	})
})
