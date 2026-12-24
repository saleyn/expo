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
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	expometrics "github.com/saleyn/expo/internal/metrics"
)

// Server handles incoming git provider webhook events
type Server struct {
	mux      *http.ServeMux
	handlers map[string]Handler
	secrets  map[string]string
}

// Provider names used for handler registration, secrets, and routing.
const (
	providerGitHub = "github"
	providerGitLab = "gitlab"
	providerGitea  = "gitea"
)

// Handler processes webhook events
type Handler interface {
	HandlePush(event *PushEvent) error
	HandlePullRequest(event *PullRequestEvent) error
}

// PushEvent represents a git push webhook event
type PushEvent struct {
	Repository Repository `json:"repository"`
	Ref        string     `json:"ref"`
	Deleted    bool       `json:"deleted"`
	Created    bool       `json:"created"`
}

// PullRequestEvent represents a pull request webhook event
type PullRequestEvent struct {
	Repository  Repository  `json:"repository"`
	Action      string      `json:"action"`
	PullRequest PullRequest `json:"pull_request"`
}

// Repository represents repository info in webhook
type Repository struct {
	Name     string `json:"name"`
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
}

// PullRequest represents PR info in webhook
type PullRequest struct {
	Head  Branch `json:"head"`
	State string `json:"state"`
}

// Branch represents branch info
type Branch struct {
	Ref string `json:"ref"`
}

// NewServer creates a new webhook server
func NewServer() *Server {
	return &Server{
		mux:      http.NewServeMux(),
		handlers: make(map[string]Handler),
		secrets:  make(map[string]string),
	}
}

// SetSecret sets the webhook secret for a provider. A provider without a secret
// rejects every request, so webhooks are never accepted unauthenticated.
func (s *Server) SetSecret(provider string, secret string) {
	s.secrets[provider] = secret
}

// authorize checks the provider's authentication header against its secret. It
// writes a 401 response and returns false when the request is not authentic.
func (s *Server) authorize(w http.ResponseWriter, provider string, r *http.Request, body []byte) bool {
	logger := log.Log.WithValues("provider", provider)

	secret := s.secrets[provider]
	if secret == "" {
		logger.Error(nil, "Webhook secret not configured, rejecting request")
		recordEvent(provider, expometrics.ResultRejectedSignature)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}

	var ok bool
	switch provider {
	case providerGitHub:
		ok = VerifySignature(body, r.Header.Get("X-Hub-Signature-256"), secret)
	case providerGitea:
		ok = verifyGiteaSignature(body, r.Header.Get("X-Gitea-Signature"), secret)
	case providerGitLab:
		ok = verifyGitLabToken(r.Header.Get("X-Gitlab-Token"), secret)
	}

	if !ok {
		logger.Info("Webhook authentication failed")
		recordEvent(provider, expometrics.ResultRejectedSignature)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// RegisterHandler registers a handler for webhook events
func (s *Server) RegisterHandler(provider string, handler Handler) {
	s.handlers[provider] = handler
}

// SetupRoutes configures webhook endpoints
func (s *Server) SetupRoutes() {
	s.mux.HandleFunc("/webhook/github", s.handleGitHub)
	s.mux.HandleFunc("/webhook/gitlab", s.handleGitLab)
	s.mux.HandleFunc("/webhook/gitea", s.handleGitea)
	s.mux.HandleFunc("/health", s.handleHealth)
}

// Serve runs the git webhook server on addr until ctx is cancelled. It is meant
// to be added to the controller manager, so it stops when the manager does.
func (s *Server) Serve(ctx context.Context, addr string) error {
	s.SetupRoutes()
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Log.Info("Starting git webhook server", "addr", addr)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			// A client that keeps its connection open must not hold up the manager's
			// shutdown.
			log.Log.Info("Git webhook server did not shut down gracefully, closing connections", "error", err.Error())
			return srv.Close()
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// recordEvent counts one git webhook request with its result.
func recordEvent(provider, result string) {
	expometrics.GitWebhookEvents.WithLabelValues(provider, result).Inc()
}

// handleGitHub processes GitHub webhook events
func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", providerGitHub)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		recordEvent(providerGitHub, expometrics.ResultError)
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	if !s.authorize(w, providerGitHub, r, body) {
		return
	}

	// result is the outcome of this request. It is counted once, on return.
	result := expometrics.ResultIgnored
	defer func() { recordEvent(providerGitHub, result) }()

	// Get event type
	eventType := r.Header.Get("X-GitHub-Event")
	logger = logger.WithValues("eventType", eventType)

	logger.Info("Received webhook event")

	handler, exists := s.handlers[providerGitHub]
	if !exists {
		logger.Info("No handler registered for GitHub")
		w.WriteHeader(http.StatusOK)
		return
	}

	// Process based on event type
	switch eventType {
	case "push":
		var event PushEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse push event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			result = expometrics.ResultError
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
		result = expometrics.ResultAccepted

	case "pull_request":
		var event PullRequestEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse PR event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid PR event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePullRequest(&event); err != nil {
			logger.Error(err, "Failed to handle PR event")
			result = expometrics.ResultError
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
		result = expometrics.ResultAccepted
	}

	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// handleGitLab processes GitLab webhook events
func (s *Server) handleGitLab(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", providerGitLab)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		recordEvent(providerGitLab, expometrics.ResultError)
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	if !s.authorize(w, providerGitLab, r, body) {
		return
	}

	result := expometrics.ResultIgnored
	defer func() { recordEvent(providerGitLab, result) }()

	eventType := r.Header.Get("X-GitLab-Event")
	logger = logger.WithValues("eventType", eventType)
	logger.Info("Received webhook event")

	handler, exists := s.handlers[providerGitLab]
	if !exists {
		logger.Info("No handler registered for GitLab")
		w.WriteHeader(http.StatusOK)
		return
	}

	// GitLab push event
	if eventType == "Push Hook" {
		var event PushEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse push event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			result = expometrics.ResultError
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
		result = expometrics.ResultAccepted
	}

	// GitLab merge request event
	if eventType == "Merge Request Hook" {
		var event PullRequestEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse merge request event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid merge request event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePullRequest(&event); err != nil {
			logger.Error(err, "Failed to handle merge request event")
			result = expometrics.ResultError
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
		result = expometrics.ResultAccepted
	}

	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// handleGitea processes Gitea webhook events
func (s *Server) handleGitea(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", providerGitea)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		recordEvent(providerGitea, expometrics.ResultError)
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	if !s.authorize(w, providerGitea, r, body) {
		return
	}

	result := expometrics.ResultIgnored
	defer func() { recordEvent(providerGitea, result) }()

	eventType := r.Header.Get("X-Gitea-Event")
	logger = logger.WithValues("eventType", eventType)
	logger.Info("Received webhook event")

	handler, exists := s.handlers[providerGitea]
	if !exists {
		logger.Info("No handler registered for Gitea")
		w.WriteHeader(http.StatusOK)
		return
	}

	// Gitea push event
	if eventType == "push" {
		var event PushEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse push event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			result = expometrics.ResultError
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
		result = expometrics.ResultAccepted
	}

	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// handleHealth handles health check requests
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// VerifySignature verifies webhook signature
func VerifySignature(payload []byte, signature string, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	// Time-safe comparison
	return hmac.Equal([]byte(signature), []byte(expectedSig))
}

// verifyGiteaSignature checks Gitea's X-Gitea-Signature header: a bare
// lowercase hex HMAC-SHA256 of the raw body.
func verifyGiteaSignature(payload []byte, signature string, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(signature), []byte(expected))
}

// verifyGitLabToken checks GitLab's X-Gitlab-Token header, which carries the
// secret itself rather than a signature.
func verifyGitLabToken(token string, secret string) bool {
	return token != "" && hmac.Equal([]byte(token), []byte(secret))
}

// BranchFromRef converts git ref to branch name e.g.,
// "refs/heads/feature/checkout-v2" -> "feature/checkout-v2"
func BranchFromRef(ref string) string {
	if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return branch
	}
	return ref
}
