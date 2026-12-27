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
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/saleyn/expo/test/utils"
)

const (
	experimentNamespace = "experiment-test"
)

var _ = Describe("Experiment Controller on k3d", Ordered, func() {

	BeforeAll(func() {
		By("creating experiment test namespace")
		cmd := exec.Command("kubectl", "create", "ns", experimentNamespace)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		By("deleting experiment test namespace")
		cmd := exec.Command("kubectl", "delete", "ns", experimentNamespace, "--ignore-not-found=true")
		_, _ = utils.Run(cmd)
	})

	Describe("Deployment Creation", func() {

		It("should create deployment from experiment", func() {
			By("creating an experiment resource")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-deployment
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 2
  traffic: none
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying deployment is created")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-deployment')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-deployment"))

			By("verifying deployment replica count")
			cmd = exec.Command("kubectl", "get", "deployment", "test-deployment",
				"-n", experimentNamespace, "-o", "jsonpath={.spec.replicas}")
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(output)).To(Equal("2"))
		})

		It("should create statefulset from experiment", func() {
			By("creating a statefulset experiment")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-statefulset
  namespace: %s
spec:
  branch: main
  workloadType: StatefulSet
  replicas: 3
  traffic: none
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying statefulset is created")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "statefulset", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-statefulset')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-statefulset"))

			By("verifying statefulset replica count")
			cmd = exec.Command("kubectl", "get", "statefulset", "test-statefulset",
				"-n", experimentNamespace, "-o", "jsonpath={.spec.replicas}")
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(output)).To(Equal("3"))
		})
	})

	Describe("Status Management", func() {

		It("should update experiment status to running", func() {
			By("verifying experiment status transitions to Running")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", "test-deployment",
					"-n", experimentNamespace, "-o", "jsonpath={.status.phase}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("Running"))
		})

		It("should update traffic serving status", func() {
			By("verifying traffic serving is set for none mode")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", "test-deployment",
					"-n", experimentNamespace, "-o", "jsonpath={.status.trafficServing}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("0%"))
		})
	})

	Describe("Traffic Modes", func() {

		It("should handle split mode traffic", func() {
			By("creating experiment with split traffic mode")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-traffic-split
  namespace: %[1]s
spec:
  branch: main
  workloadType: Deployment
  # The canary is written only once a pod is ready, so the pods run an
  # image that k3s already holds and that starts at once.
  image: rancher/mirrored-pause:3.6
  replicas: 2
  traffic: split
  host: api-canary.example.com
  trafficPercent: 20
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: test-traffic-split-prod
  namespace: %[1]s
spec:
  rules:
  - host: api-canary.example.com
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: test-traffic-split-prod
            port:
              number: 80
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying deployment is created")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-traffic-split')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-traffic-split"))

			By("verifying ingress is created for canary")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "ingress", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-traffic-split-canary')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-traffic-split-canary"))

			By("verifying traffic serving shows correct percentage")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", "test-traffic-split",
					"-n", experimentNamespace, "-o", "jsonpath={.status.trafficServing}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("20%"))
		})

		It("should handle all mode traffic", func() {
			// All mode joins the pool chosen by baselineSelector, so a production
			// pod must exist first. It only has to exist, not run: the controller
			// copies its spec and counts it, and the pause image k3s ships keeps
			// the test independent of registry pulls.
			By("creating a baseline production pod")
			baselineYAML := fmt.Sprintf(`
apiVersion: v1
kind: Pod
metadata:
  name: traffic-all-prod-0
  namespace: %s
  labels:
    app: traffic-all-prod
spec:
  containers:
  - name: app
    image: rancher/mirrored-pause:3.6
    imagePullPolicy: IfNotPresent
`, experimentNamespace)
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(baselineYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("creating experiment with all traffic mode")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-traffic-all
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 2
  traffic: all
  baselineSelector:
    app: traffic-all-prod
`, experimentNamespace)

			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying traffic serving shows pool mode")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", "test-traffic-all",
					"-n", experimentNamespace, "-o", "jsonpath={.status.trafficServing}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("67%"), "2 experiment replicas out of 3 pods in the pool")
		})
	})

	Describe("ConfigMap Management", func() {

		It("should create configmap from experiment config", func() {
			By("creating experiment with config")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-config
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: none
  config:
    LOG_LEVEL: debug
    FEATURE_FLAG: enabled
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying configmap is created")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "configmap", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-config-config')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-config-config"))

			By("verifying configmap contains correct data")
			cmd = exec.Command("kubectl", "get", "configmap", "test-config-config",
				"-n", experimentNamespace, "-o", "jsonpath={.data.LOG_LEVEL}")
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(output)).To(Equal("debug"))
		})
	})

	Describe("Experiment Disabling", func() {

		It("should disable experiment and clean up resources", func() {
			By("creating an experiment to disable")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-cleanup
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: none
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying deployment is created")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-cleanup')].metadata.name}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(Equal("test-cleanup"))

			By("disabling the experiment")
			expYAML = fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-cleanup
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: none
  enabled: false
`, experimentNamespace)

			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("verifying deployment is deleted")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-cleanup')].metadata.name}")
				output, _ := utils.Run(cmd)
				return strings.TrimSpace(output)
			}, 30*time.Second, 1*time.Second).Should(BeEmpty())

			By("verifying experiment status is Disabled")
			cmd = exec.Command("kubectl", "get", "experiment", "test-cleanup",
				"-n", experimentNamespace, "-o", "jsonpath={.status.phase}")
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(output)).To(Equal("Disabled"))
		})
	})

	Describe("TTL and Auto-Cleanup", func() {

		It("should auto-disable experiment when TTL expires", func() {
			By("creating experiment with TTL")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-ttl-expiry
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: 10s
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("waiting for TTL to expire")
			time.Sleep(12 * time.Second)

			By("verifying experiment status transitions to Disabled")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "experiment", "test-ttl-expiry",
					"-n", experimentNamespace, "-o", "jsonpath={.status.phase}")
				output, err := utils.Run(cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}, 20*time.Second, 1*time.Second).Should(Equal("Disabled"))

			By("verifying deployment is cleaned up")
			Eventually(func() string {
				cmd := exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
					"-o", "jsonpath={.items[?(@.metadata.name=='test-ttl-expiry')].metadata.name}")
				output, _ := utils.Run(cmd)
				return strings.TrimSpace(output)
			}, 20*time.Second, 1*time.Second).Should(BeEmpty())
		})
	})

	Describe("Cluster Targeting", func() {

		It("should skip reconciliation when not targeted for cluster", func() {
			By("getting current cluster name")
			cmd := exec.Command("kubectl", "config", "current-context")
			contextOutput, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			currentContext := strings.TrimSpace(contextOutput)

			// Extract cluster name from context (k3d-<clustername>)
			clusterName := strings.TrimPrefix(currentContext, "k3d-")
			if clusterName == currentContext {
				// If not in k3d format, use a dummy cluster name
				clusterName = "non-matching-cluster"
			}

			By("creating experiment targeting different cluster")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-cluster-target
  namespace: %s
spec:
  branch: main
  workloadType: Deployment
  replicas: 1
  traffic: none
  targetClusters:
    - non-existent-cluster
`, experimentNamespace)

			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("waiting and verifying deployment is not created")
			time.Sleep(2 * time.Second)
			cmd = exec.Command("kubectl", "get", "deployment", "-n", experimentNamespace,
				"-o", "jsonpath={.items[?(@.metadata.name=='test-cluster-target')].metadata.name}")
			output, err := utils.Run(cmd)
			if err == nil {
				Expect(strings.TrimSpace(output)).To(BeEmpty())
			}
		})
	})

	Describe("Error Handling", func() {

		It("should handle invalid experiment spec gracefully", func() {
			By("creating experiment with invalid workload type")
			expYAML := fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-invalid
  namespace: %s
spec:
  branch: main
  workloadType: InvalidType
  replicas: 1
  traffic: none
`, experimentNamespace)

			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(expYAML)
			_, err := utils.Run(cmd)
			// Apply should fail due to CRD validation
			Expect(err).To(HaveOccurred())
		})
	})

})
