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
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TestStatusDropsWhatNoLongerHolds follows a split experiment from its wait for
// a pod to Running and to a disable, and checks that neither the message of the
// wait nor the pod count outlives what it describes.
func TestStatusDropsWhatNoLongerHolds(t *testing.T) {
	exp := splitExperiment("experiment-dyn-stale", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	_ = f.pass()
	if got := f.stored(); got.Status.Phase != experimentalv1.PhasePending || got.Status.Message == "" {
		t.Fatalf("phase %s, message %q; want Pending with a message", got.Status.Phase, got.Status.Message)
	}
	f.setReady(1)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	got := f.stored()
	if got.Status.Phase != experimentalv1.PhaseRunning || got.Status.Message != "" || got.Status.PodsReady != "1/1" {
		t.Errorf("phase %s, message %q, podsReady %q; want Running, no message, 1/1",
			got.Status.Phase, got.Status.Message, got.Status.PodsReady)
	}

	// A disable that ends a wait must not keep the message of the wait.
	f.setReady(0)
	_ = f.pass()
	if got = f.stored(); got.Status.Message == "" {
		t.Fatal("no message while waiting again")
	}
	f.update(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })
	for range 2 {
		if err := f.pass(); err != nil {
			t.Fatal(err)
		}
		got = f.stored()
		if got.Status.Phase != experimentalv1.PhaseDisabled || got.Status.Message != "" || got.Status.PodsReady != "" {
			t.Errorf("phase %s, message %q, podsReady %q; want Disabled and neither",
				got.Status.Phase, got.Status.Message, got.Status.PodsReady)
		}
	}
}

// TestClusterNameIsReadOncePerPass checks that a pass which learned the cluster
// name does not read it again, so a failed second read cannot take a healthy
// experiment for one of another cluster.
func TestClusterNameIsReadOncePerPass(t *testing.T) {
	t.Setenv("CLUSTER_NAME", "")
	reads := 0
	exp := splitExperiment("experiment-dyn-named", statusHost, 10)
	exp.Spec.TargetClusters = []string{defaultClusterName}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == clusterInfoConfigMap {
				if reads++; reads%2 == 0 {
					return errAPI
				}
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}, readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if got := f.stored(); reads != 1 || got.Status.Phase != experimentalv1.PhaseRunning {
		t.Errorf("%d reads, phase %s (%s); want one read and Running", reads, got.Status.Phase, got.Status.Message)
	}
	// The next pass cannot read the name. It is retried, and changes
	// nothing.
	if err := f.pass(); err == nil {
		t.Error("a failed read of the cluster name was not returned")
	}
	if got := f.stored(); got.Status.Phase != experimentalv1.PhaseRunning || got.Status.TrafficServing != servingTenPercent {
		t.Errorf("phase %s, serving %s after a failed read; want no change", got.Status.Phase, got.Status.TrafficServing)
	}
}
