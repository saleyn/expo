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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// recordingHandler is a Handler that records calls and returns configured
// errors.
type recordingHandler struct {
	pushErr  error
	prErr    error
	pushes   int
	requests int
}

func (h *recordingHandler) HandlePush(_ *PushEvent) error {
	h.pushes++
	return h.pushErr
}

func (h *recordingHandler) HandlePullRequest(_ *PullRequestEvent) error {
	h.requests++
	return h.prErr
}

const testWebhookSecret = "test-webhook-secret"

func newTestServer(provider string, h Handler) *Server {
	s := NewServer()
	if h != nil {
		s.RegisterHandler(provider, h)
	}
	for _, p := range []string{providerGitHub, providerGitLab, providerGitea} {
		s.SetSecret(p, testWebhookSecret)
	}
	s.SetupRoutes()
	return s
}

// authMode selects how a test request authenticates.
type authMode int

const (
	authNone     authMode = iota // no credential header at all
	authValid                    // correct credential for the provider
	authWrong                    // credential that does not match the secret
	authTampered                 // signature computed over a different body
)

func githubSignature(body string) string {
	mac := hmac.New(sha256.New, []byte(testWebhookSecret))
	_, _ = mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func giteaSignature(body string) string {
	mac := hmac.New(sha256.New, []byte(testWebhookSecret))
	_, _ = mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func serve(t *testing.T, s *Server, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, want, rec.Body.String())
	}
}

const pushBody = `{"ref":"refs/heads/feature/x","deleted":true,"repository":{"full_name":"a/b"}}`
const prBody = `{"action":"closed","repository":{"full_name":"a/b"},"pull_request":{"head":{"ref":"feature/x"}}}`

func TestVerifySignature(t *testing.T) {
	const secret = "s3cret"
	payload := []byte(pushBody)

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	valid := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !VerifySignature(payload, valid, secret) {
		t.Error("valid signature rejected")
	}
	if VerifySignature([]byte(prBody), valid, secret) {
		t.Error("signature accepted for a different payload")
	}
	if VerifySignature(payload, valid, "other") {
		t.Error("signature accepted with a different secret")
	}
	if VerifySignature(payload, "", secret) {
		t.Error("empty signature accepted")
	}
}

func TestRegisterHandlerAndAdmissionValidator(t *testing.T) {
	s := NewServer()
	if s.admissionValidator != nil {
		t.Fatal("new server should have no admission validator")
	}
	s.SetAdmissionValidator(NewAdmissionValidator([]string{"staging-eu"}))
	if s.admissionValidator == nil {
		t.Fatal("SetAdmissionValidator did not set the validator")
	}
	h := &recordingHandler{}
	s.RegisterHandler("github", h)
	if s.handlers["github"] != h {
		t.Fatal("RegisterHandler did not register the handler")
	}
}

func TestHealthEndpoint(t *testing.T) {
	s := newTestServer("", nil)
	rec := serve(t, s, httptest.NewRequest(http.MethodGet, "/health", nil))
	expectStatus(t, rec, http.StatusOK)
	if rec.Body.String() != "OK" {
		t.Errorf("body = %q, want OK", rec.Body.String())
	}
}

func TestGitHubWebhook(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		auth       authMode
		event      string
		body       string
		handler    *recordingHandler
		noHandler  bool
		wantStatus int
		wantPushes int
		wantPRs    int
	}{
		{name: testNameMethodNotAllowed, method: http.MethodGet, auth: authValid, wantStatus: http.StatusMethodNotAllowed},
		{name: "missing signature", method: http.MethodPost, event: testPushEvent, body: pushBody, wantStatus: http.StatusUnauthorized},
		{name: testNameNoHandler, method: http.MethodPost, auth: authValid, event: testPushEvent, body: pushBody, noHandler: true, wantStatus: http.StatusOK},
		{name: "push dispatched", method: http.MethodPost, auth: authValid, event: testPushEvent, body: pushBody, handler: &recordingHandler{}, wantStatus: http.StatusOK, wantPushes: 1},
		{name: "pull request dispatched", method: http.MethodPost, auth: authValid, event: testPREvent, body: prBody, handler: &recordingHandler{}, wantStatus: http.StatusOK, wantPRs: 1},
		{name: "unknown event ignored", method: http.MethodPost, auth: authValid, event: "ping", body: "{}", handler: &recordingHandler{}, wantStatus: http.StatusOK},
		{name: testNameInvalidPushBody, method: http.MethodPost, auth: authValid, event: testPushEvent, body: "{", handler: &recordingHandler{}, wantStatus: http.StatusBadRequest},
		{name: "invalid pull request body", method: http.MethodPost, auth: authValid, event: testPREvent, body: "{", handler: &recordingHandler{}, wantStatus: http.StatusBadRequest},
		{name: testNamePushHandlerError, method: http.MethodPost, auth: authValid, event: testPushEvent, body: pushBody, handler: &recordingHandler{pushErr: errors.New("boom")}, wantStatus: http.StatusInternalServerError, wantPushes: 1},
		{name: "pull request handler error", method: http.MethodPost, auth: authValid, event: testPREvent, body: prBody, handler: &recordingHandler{prErr: errors.New("boom")}, wantStatus: http.StatusInternalServerError, wantPRs: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h Handler
			if tt.handler != nil {
				h = tt.handler
			}
			s := newTestServer("github", h)
			if tt.noHandler {
				s = newTestServer("", nil)
			}

			req := httptest.NewRequest(tt.method, "/webhook/github", strings.NewReader(tt.body))
			switch tt.auth {
			case authValid:
				req.Header.Set("X-Hub-Signature-256", githubSignature(tt.body))
			case authWrong:
				req.Header.Set("X-Hub-Signature-256", "sha256=00ff")
			case authTampered:
				req.Header.Set("X-Hub-Signature-256", githubSignature(pushBody+" "))
			}
			if tt.event != "" {
				req.Header.Set("X-GitHub-Event", tt.event)
			}

			rec := serve(t, s, req)
			expectStatus(t, rec, tt.wantStatus)
			if tt.handler != nil {
				if tt.handler.pushes != tt.wantPushes || tt.handler.requests != tt.wantPRs {
					t.Errorf("handler calls push=%d pr=%d, want push=%d pr=%d",
						tt.handler.pushes, tt.handler.requests, tt.wantPushes, tt.wantPRs)
				}
			}
		})
	}
}

func TestGitLabWebhook(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		event      string
		body       string
		handler    *recordingHandler
		noHandler  bool
		auth       authMode
		wantStatus int
		wantPushes int
		wantPRs    int
	}{
		{name: testNameMethodNotAllowed, auth: authValid, method: http.MethodGet, wantStatus: http.StatusMethodNotAllowed},
		{name: testNameNoHandler, auth: authValid, method: http.MethodPost, event: testGitLabPushHook, body: pushBody, noHandler: true, wantStatus: http.StatusOK},
		{name: "push hook dispatched", method: http.MethodPost, auth: authValid, event: testGitLabPushHook, body: pushBody, handler: &recordingHandler{}, wantStatus: http.StatusOK, wantPushes: 1},
		{name: "merge request hook dispatched", method: http.MethodPost, auth: authValid, event: testGitLabMRHook, body: prBody, handler: &recordingHandler{}, wantStatus: http.StatusOK, wantPRs: 1},
		{name: "unknown event ignored", method: http.MethodPost, auth: authValid, event: "Issue Hook", body: "{}", handler: &recordingHandler{}, wantStatus: http.StatusOK},
		{name: testNameInvalidPushBody, auth: authValid, method: http.MethodPost, event: testGitLabPushHook, body: "{", handler: &recordingHandler{}, wantStatus: http.StatusBadRequest},
		{name: "invalid merge request body", method: http.MethodPost, auth: authValid, event: testGitLabMRHook, body: "{", handler: &recordingHandler{}, wantStatus: http.StatusBadRequest},
		{name: testNamePushHandlerError, auth: authValid, method: http.MethodPost, event: testGitLabPushHook, body: pushBody, handler: &recordingHandler{pushErr: errors.New("boom")}, wantStatus: http.StatusInternalServerError, wantPushes: 1},
		{name: "merge request handler error", method: http.MethodPost, auth: authValid, event: testGitLabMRHook, body: prBody, handler: &recordingHandler{prErr: errors.New("boom")}, wantStatus: http.StatusInternalServerError, wantPRs: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h Handler
			if tt.handler != nil {
				h = tt.handler
			}
			s := newTestServer("gitlab", h)
			if tt.noHandler {
				s = newTestServer("", nil)
			}

			req := httptest.NewRequest(tt.method, "/webhook/gitlab", strings.NewReader(tt.body))
			switch tt.auth {
			case authValid:
				req.Header.Set("X-Gitlab-Token", testWebhookSecret)
			case authWrong:
				req.Header.Set("X-Gitlab-Token", "not-the-secret")
			}
			if tt.event != "" {
				req.Header.Set("X-GitLab-Event", tt.event)
			}

			rec := serve(t, s, req)
			expectStatus(t, rec, tt.wantStatus)
			if tt.handler != nil {
				if tt.handler.pushes != tt.wantPushes || tt.handler.requests != tt.wantPRs {
					t.Errorf("handler calls push=%d pr=%d, want push=%d pr=%d",
						tt.handler.pushes, tt.handler.requests, tt.wantPushes, tt.wantPRs)
				}
			}
		})
	}
}

func TestGiteaWebhook(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		event      string
		body       string
		handler    *recordingHandler
		noHandler  bool
		auth       authMode
		wantStatus int
		wantPushes int
	}{
		{name: testNameMethodNotAllowed, auth: authValid, method: http.MethodGet, wantStatus: http.StatusMethodNotAllowed},
		{name: testNameNoHandler, auth: authValid, method: http.MethodPost, event: testPushEvent, body: pushBody, noHandler: true, wantStatus: http.StatusOK},
		{name: "push dispatched", method: http.MethodPost, auth: authValid, event: testPushEvent, body: pushBody, handler: &recordingHandler{}, wantStatus: http.StatusOK, wantPushes: 1},
		{name: "pull request event ignored", method: http.MethodPost, auth: authValid, event: testPREvent, body: prBody, handler: &recordingHandler{}, wantStatus: http.StatusOK},
		{name: testNameInvalidPushBody, auth: authValid, method: http.MethodPost, event: testPushEvent, body: "{", handler: &recordingHandler{}, wantStatus: http.StatusBadRequest},
		{name: testNamePushHandlerError, auth: authValid, method: http.MethodPost, event: testPushEvent, body: pushBody, handler: &recordingHandler{pushErr: errors.New("boom")}, wantStatus: http.StatusInternalServerError, wantPushes: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h Handler
			if tt.handler != nil {
				h = tt.handler
			}
			s := newTestServer("gitea", h)
			if tt.noHandler {
				s = newTestServer("", nil)
			}

			req := httptest.NewRequest(tt.method, "/webhook/gitea", strings.NewReader(tt.body))
			switch tt.auth {
			case authValid:
				req.Header.Set("X-Gitea-Signature", giteaSignature(tt.body))
			case authWrong:
				req.Header.Set("X-Gitea-Signature", "00ff")
			}
			if tt.event != "" {
				req.Header.Set("X-Gitea-Event", tt.event)
			}

			rec := serve(t, s, req)
			expectStatus(t, rec, tt.wantStatus)
			if tt.handler != nil && tt.handler.pushes != tt.wantPushes {
				t.Errorf("push calls = %d, want %d", tt.handler.pushes, tt.wantPushes)
			}
		})
	}
}

func admissionRequest(t *testing.T, resource string) []byte {
	t.Helper()
	review := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{Kind: "AdmissionReview", APIVersion: "admission.k8s.io/v1"},
		Request: &admissionv1.AdmissionRequest{
			UID:       "uid-1",
			Operation: admissionv1.Create,
			Resource:  metav1.GroupVersionResource{Group: "expo.aleynikov.org", Version: "v1", Resource: resource},
			Name:      testExperimentName,
		},
	}
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatalf("marshal admission review: %v", err)
	}
	return body
}

func TestAdmissionValidationEndpoint(t *testing.T) {
	t.Run(testNameMethodNotAllowed, func(t *testing.T) {
		s := newTestServer("", nil)
		s.SetAdmissionValidator(NewAdmissionValidator([]string{}))
		expectStatus(t, serve(t, s, httptest.NewRequest(http.MethodGet, "/validate/experiment", nil)), http.StatusMethodNotAllowed)
	})

	t.Run("validator not configured", func(t *testing.T) {
		s := newTestServer("", nil)
		req := httptest.NewRequest(http.MethodPost, "/validate/experiment", strings.NewReader("{}"))
		expectStatus(t, serve(t, s, req), http.StatusInternalServerError)
	})

	t.Run("invalid body", func(t *testing.T) {
		s := newTestServer("", nil)
		s.SetAdmissionValidator(NewAdmissionValidator([]string{}))
		req := httptest.NewRequest(http.MethodPost, "/validate/experiment", strings.NewReader("{"))
		expectStatus(t, serve(t, s, req), http.StatusBadRequest)
	})

	t.Run("experiment is validated and UID echoed", func(t *testing.T) {
		s := newTestServer("", nil)
		s.SetAdmissionValidator(NewAdmissionValidator([]string{}))
		req := httptest.NewRequest(http.MethodPost, "/validate/experiment", strings.NewReader(string(admissionRequest(t, "experiments"))))
		rec := serve(t, s, req)
		expectStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}

		var out admissionv1.AdmissionReview
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Response == nil {
			t.Fatal("response missing")
		}
		if out.Response.UID != "uid-1" {
			t.Errorf("response UID = %q, want uid-1", out.Response.UID)
		}
	})

	t.Run("other resources are allowed", func(t *testing.T) {
		s := newTestServer("", nil)
		s.SetAdmissionValidator(NewAdmissionValidator([]string{}))
		req := httptest.NewRequest(http.MethodPost, "/validate/experiment", strings.NewReader(string(admissionRequest(t, "pods"))))
		rec := serve(t, s, req)
		expectStatus(t, rec, http.StatusOK)

		var out admissionv1.AdmissionReview
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Response == nil || !out.Response.Allowed {
			t.Errorf("non-experiment resource should be allowed, got %+v", out.Response)
		}
	})
}

func TestWebhookRejectsWhenSecretNotConfigured(t *testing.T) {
	h := &recordingHandler{}
	s := NewServer()
	s.RegisterHandler(providerGitHub, h)
	s.RegisterHandler(providerGitLab, h)
	s.RegisterHandler(providerGitea, h)
	s.SetupRoutes()

	// Credentials that would be valid if a secret were configured.
	gh := httptest.NewRequest(http.MethodPost, "/webhook/github", strings.NewReader(pushBody))
	gh.Header.Set("X-Hub-Signature-256", githubSignature(pushBody))
	gh.Header.Set("X-GitHub-Event", testPushEvent)
	expectStatus(t, serve(t, s, gh), http.StatusUnauthorized)

	gl := httptest.NewRequest(http.MethodPost, "/webhook/gitlab", strings.NewReader(pushBody))
	gl.Header.Set("X-Gitlab-Token", "")
	gl.Header.Set("X-GitLab-Event", testGitLabPushHook)
	expectStatus(t, serve(t, s, gl), http.StatusUnauthorized)

	gt := httptest.NewRequest(http.MethodPost, "/webhook/gitea", strings.NewReader(pushBody))
	gt.Header.Set("X-Gitea-Signature", giteaSignature(pushBody))
	gt.Header.Set("X-Gitea-Event", testPushEvent)
	expectStatus(t, serve(t, s, gt), http.StatusUnauthorized)

	if h.pushes != 0 {
		t.Errorf("handler ran %d times without a configured secret", h.pushes)
	}
}

func TestServeStopsWhenContextCancelled(t *testing.T) {
	s := NewServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, "127.0.0.1:0") }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve after cancel returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after the context was cancelled")
	}
}

func TestServeReturnsListenError(t *testing.T) {
	s := NewServer()
	if err := s.Serve(context.Background(), "invalid-address:notaport"); err == nil {
		t.Error("Serve should return an error for an unusable address")
	}
}

func TestServeHandlesHTTPUntilCancelled(t *testing.T) {
	// Reserve a free loopback port, then hand the address to Serve.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()

	s := NewServer()
	s.SetSecret(providerGitHub, testWebhookSecret)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, addr) }()

	// Wait until the listener is up.
	base := "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get(base + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("/health status = %d, want 200", resp.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Routes are live over the network, and authentication is enforced.
	resp, err := http.Post(base+"/webhook/github", "application/json", strings.NewReader(pushBody))
	if err != nil {
		t.Fatalf("POST /webhook/github: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unsigned webhook status = %d, want 401", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve returned %v after cancel, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not stop after cancel")
	}
}
