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

package webhook

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func conflictError(name string) error {
	return apierrors.NewConflict(schema.GroupResource{Group: "expo.aleynikov.org", Resource: "experiments"}, name, errors.New("stale"))
}

func TestDisableRetriesStatusConflict(t *testing.T) {
	conflicts := 1
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if conflicts > 0 {
				conflicts--
				return conflictError(obj.GetName())
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	wasEnabled, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if err != nil {
		t.Fatalf("disableExperiment should retry a status conflict: %v", err)
	}
	if !wasEnabled {
		t.Error("disableExperiment reported the experiment as already disabled")
	}
	if exp := getExperiment(t, c, testExpA); exp.Status.Message != "msg" {
		t.Errorf("status message = %q, want msg", exp.Status.Message)
	}
}

func TestDisableReturnsNonConflictStatusError(t *testing.T) {
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
			return errors.New("status forbidden")
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	if _, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg"); err == nil {
		t.Fatal("disableExperiment should return a non-conflict status error")
	}
}

func TestDisableGivesUpAfterRepeatedConflicts(t *testing.T) {
	funcs := &interceptor.Funcs{
		SubResourceUpdate: func(_ context.Context, _ client.Client, _ string, obj client.Object, _ ...client.SubResourceUpdateOption) error {
			return conflictError(obj.GetName())
		},
	}
	c := newFakeClient(t, funcs, newExperiment(testExpA, checkoutBranch, nil))
	h := NewExperimentHandler(c)

	_, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExpA}, mergeEvent, "msg")
	if !apierrors.IsConflict(err) {
		t.Fatalf("disableExperiment error = %v, want the last conflict", err)
	}
}

func TestDisableReportsMissingExperiment(t *testing.T) {
	c := newFakeClient(t, nil)
	h := NewExperimentHandler(c)
	if _, err := h.disableExperiment(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "absent"}, mergeEvent, "msg"); !apierrors.IsNotFound(err) {
		t.Fatalf("disableExperiment error = %v, want not found", err)
	}
}

// errBody is a request body that cannot be read.
type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("broken connection") }
func (errBody) Close() error             { return nil }

func TestProvidersRejectUnreadableBodies(t *testing.T) {
	for _, path := range []string{"/webhook/gitlab", "/webhook/gitea"} {
		t.Run(path, func(t *testing.T) {
			s := NewServer()
			s.SetupRoutes()
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Body = errBody{}
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
			}
		})
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func TestServeStopsWhenContextIsCancelled(t *testing.T) {
	s := NewServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, freeAddr(t)) }()

	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve() after cancel = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve() did not return after the context was cancelled")
	}
}

func TestServeReportsListenFailure(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	s := NewServer()
	err = s.Serve(context.Background(), l.Addr().String())
	if err == nil || !strings.Contains(err.Error(), "address already in use") && !strings.Contains(err.Error(), "bind") {
		t.Fatalf("Serve() on a busy address = %v, want a listen error", err)
	}
}
