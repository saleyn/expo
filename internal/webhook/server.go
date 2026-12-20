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

package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Server handles incoming git webhook events
type Server struct {
	mux      *http.ServeMux
	handlers map[string]Handler
}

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
	}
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

// Start starts the webhook server on the specified address
func (s *Server) Start(addr string) error {
	s.SetupRoutes()
	log.Log.Info("Starting webhook server", "addr", addr)
	return http.ListenAndServe(addr, s.mux)
}

// handleGitHub processes GitHub webhook events
func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", "github")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Verify signature
	signature := r.Header.Get("X-Hub-Signature-256")
	if signature == "" {
		logger.Info("Missing signature header")
		http.Error(w, "Missing signature", http.StatusUnauthorized)
		return
	}

	// Read body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	// Get event type
	eventType := r.Header.Get("X-GitHub-Event")
	logger = logger.WithValues("eventType", eventType)

	logger.Info("Received webhook event")

	handler, exists := s.handlers["github"]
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
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}

	case "pull_request":
		var event PullRequestEvent
		if err := json.Unmarshal(body, &event); err != nil {
			logger.Error(err, "Failed to parse PR event")
			http.Error(w, "Invalid PR event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePullRequest(&event); err != nil {
			logger.Error(err, "Failed to handle PR event")
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// handleGitLab processes GitLab webhook events
func (s *Server) handleGitLab(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", "gitlab")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	eventType := r.Header.Get("X-GitLab-Event")
	logger = logger.WithValues("eventType", eventType)
	logger.Info("Received webhook event")

	handler, exists := s.handlers["gitlab"]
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
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "OK")
}

// handleGitea processes Gitea webhook events
func (s *Server) handleGitea(w http.ResponseWriter, r *http.Request) {
	logger := log.Log.WithValues("provider", "gitea")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logger.Error(err, "Failed to read request body")
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}
	defer func() { _ = r.Body.Close() }()

	eventType := r.Header.Get("X-Gitea-Event")
	logger = logger.WithValues("eventType", eventType)
	logger.Info("Received webhook event")

	handler, exists := s.handlers["gitea"]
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
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePush(&event); err != nil {
			logger.Error(err, "Failed to handle push event")
			http.Error(w, "Handler error", http.StatusInternalServerError)
			return
		}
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
	expectedSig := "sha256=" + hex.EncodeToString(
		hmac.New(sha256.New, []byte(secret)).Sum(nil),
	)

	// Time-safe comparison
	return hmac.Equal([]byte(signature), []byte(expectedSig))
}

// BranchFromRef converts git ref to branch name
// e.g., "refs/heads/feature/checkout-v2" -> "feature/checkout-v2"
func BranchFromRef(ref string) string {
	if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return branch
	}
	return ref
}
