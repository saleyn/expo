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
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// TestE2E runs the e2e test suite against a k3d cluster.
//
// The cluster must already have the controller deployed; `make test-k3d` does
// that and then runs this suite. The suite never creates or deletes a cluster.
//
// To enable kubectl kuberc (use custom kubectl configurations), set:
// KUBECTL_KUBERC=true By default, kuberc is disabled to ensure consistent test
// behavior across different environments.
func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	_, _ = fmt.Fprintf(GinkgoWriter, "Starting experiment-k8s-controller e2e test suite\n")
	RunSpecs(t, "e2e suite")
}

var _ = BeforeSuite(func() {
	configureKubectlKubeRC()

	if os.Getenv("E2E_EXTERNAL_CLUSTER") != "true" {
		Fail("the e2e suite needs a deployed k3d cluster; run `make test-k3d`, " +
			"or set E2E_EXTERNAL_CLUSTER=true when the cluster is already set up")
	}
	_, _ = fmt.Fprintf(GinkgoWriter, "Using the k3d cluster from the current kubeconfig\n")

	// Specs in any container need the controller to accept the e2e cluster name,
	// so the flag is set once here rather than in a single container's BeforeAll.
	enableValidClusterNames(e2eClusterName)
})

// Disable kubectl kuberc by default for test isolation. This prevents local
// kubectl configurations from affecting test behavior. To enable kuberc, set:
// KUBECTL_KUBERC=true
func configureKubectlKubeRC() {
	if os.Getenv("KUBECTL_KUBERC") != "true" {
		By("disabling kubectl kuberc for test isolation")
		err := os.Setenv("KUBECTL_KUBERC", "false")
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "Failed to disable kubectl kuberc")
		_, _ = fmt.Fprintf(GinkgoWriter,
			"kubectl kuberc disabled for consistent test behavior (override with KUBECTL_KUBERC=true)\n")
	} else {
		_, _ = fmt.Fprintf(GinkgoWriter, "kubectl kuberc enabled (KUBECTL_KUBERC=true)\n")
	}
}
