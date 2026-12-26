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
	"errors"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestParentNotAcceptedIsPending checks that a route that no parent accepts
// leaves the experiment Pending, because its weights wait for acceptance, while
// an API failure still fails it.
func TestParentNotAcceptedIsPending(t *testing.T) {
	ctx := context.Background()
	s := statusScheme(t)
	exp := splitExperiment("experiment-dyn-pending", statusHost, 10)
	exp.UID = "pending"
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(exp).
		WithStatusSubresource(exp).Build()
	router := &recordingRouter{
		err: configErrorWithReason(reasonParentNotAccepted, "HTTPRoute r is not accepted"),
	}
	r := &ExperimentReconciler{Client: c, Scheme: s, Router: router}
	key := client.ObjectKeyFromObject(exp)
	req := ctrl.Request{NamespacedName: key}

	if _, err := r.Reconcile(ctx, req); errorReason(err) != reasonParentNotAccepted {
		t.Fatalf("Reconcile error = %v, want reason %q", err, reasonParentNotAccepted)
	}
	stored := &experimentalv1.Experiment{}
	if err := c.Get(ctx, key, stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != experimentalv1.PhasePending {
		t.Errorf("phase = %q, want %q", stored.Status.Phase, experimentalv1.PhasePending)
	}
	if msg := stored.Status.Message; msg == "" {
		t.Error("message is empty, want it to say that the routing is waiting")
	}

	apiErr := errors.New("API failure")
	router.err = apiErr
	if _, err := r.Reconcile(ctx, req); !errors.Is(err, apiErr) {
		t.Fatalf("Reconcile error = %v, want %v", err, apiErr)
	}
	if err := c.Get(ctx, key, stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != experimentalv1.PhaseFailed {
		t.Errorf("phase after an API failure = %q, want %q",
			stored.Status.Phase, experimentalv1.PhaseFailed)
	}
}
