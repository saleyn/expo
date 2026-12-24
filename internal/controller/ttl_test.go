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

package controller

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

var _ = Describe("TTL parsing", func() {
	// The previous parser multiplied nanoseconds by the unit and overflowed
	// int64, so "1h" came out as about 2.9s and "48h" as a negative duration.
	DescribeTable("should parse TTL values to their exact duration",
		func(input string, expected time.Duration) {
			got, err := experimentalv1.ParseTTL(input)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(expected))
		},
		Entry("hours", "1h", time.Hour),
		Entry("many hours", "48h", 48*time.Hour),
		Entry("days", "7d", 7*24*time.Hour),
		Entry("fractional days", "1.5d", 36*time.Hour),
		Entry("minutes", "30m", 30*time.Minute),
		Entry("seconds", "60s", 60*time.Second),
		Entry("compound", "1h30m", 90*time.Minute),
		Entry("milliseconds", "500ms", 500*time.Millisecond),
	)

	DescribeTable("should reject malformed TTL values",
		func(input string) {
			_, err := experimentalv1.ParseTTL(input)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", ""),
		Entry("no number", "d"),
		Entry("unknown unit", "5w"),
		Entry("out of range", "1e300d"),
	)

	It("should keep an Experiment with a long TTL enabled", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		ttl := "1h"
		key := types.NamespacedName{Name: "test-long-ttl", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				TTL:          &ttl,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).Should(Succeed())

		phase := func() experimentalv1.ExperimentPhase {
			current := &experimentalv1.Experiment{}
			if err := k8sClient.Get(ctx, key, current); err != nil {
				return ""
			}
			return current.Status.Phase
		}
		Eventually(phase, 15*time.Second, 200*time.Millisecond).Should(Equal(experimentalv1.PhaseRunning))

		// With the old parser, "1h" expired after about 2.9s.
		Consistently(phase, 8*time.Second, 500*time.Millisecond).Should(Equal(experimentalv1.PhaseRunning))
	})
})
