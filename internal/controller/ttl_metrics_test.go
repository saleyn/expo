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
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

var _ = Describe("TTL auto-disable metric", func() {
	It("should count one TTL disable and no more on re-reconcile", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		ttl := "1h"
		key := types.NamespacedName{Name: "test-ttl-metric", Namespace: testNamespace}
		exp := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: experimentalv1.ExperimentSpec{
				Branch:       testBranch,
				WorkloadType: experimentalv1.WorkloadTypeDeployment,
				TTL:          &ttl,
			},
		}
		Expect(k8sClient.Create(ctx, exp)).To(Succeed())

		// The API server sets the creation time to now, so the TTL has not
		// expired. Backdate the in-memory copy so the expiry check sees the TTL
		// as used up. Update does not take the creation time from the request.
		Expect(k8sClient.Get(ctx, key, exp)).To(Succeed())
		exp.CreationTimestamp = metav1.NewTime(time.Now().Add(-48 * time.Hour))

		reconciler := &ExperimentReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		counter := expometrics.AutoDisables.WithLabelValues(expometrics.ReasonTTL, "")
		before := testutil.ToFloat64(counter)

		handled, err := reconciler.handleTTLExpiration(ctx, exp)
		Expect(err).NotTo(HaveOccurred())
		Expect(handled).To(BeTrue())
		Expect(testutil.ToFloat64(counter)).To(Equal(before + 1))

		// The stored experiment has not expired, so a later pass runs
		// it and counts nothing. TestTTLStopLeavesTheSpec covers one
		// that stays expired.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		Expect(testutil.ToFloat64(counter)).To(Equal(before + 1))
	})
})
