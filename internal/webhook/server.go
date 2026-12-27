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
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	expometrics "github.com/saleyn/expo/internal/metrics"
)

// Server handles incoming git provider webhook events
type Server struct {
	mux      *http.ServeMux
	handlers map[string]Handler
	secrets  map[string]string
	// bodies is the memory left for request bodies. See bodyBudget.
	bodies bodyBudget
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

// PushEvent represents a git push webhook event. Deleted is set for a push
// that deletes its ref, whichever way the provider reports that.
type PushEvent struct {
	Repository Repository `json:"repository"`
	Ref        string     `json:"ref"`
	After      string     `json:"after"`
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

// PullRequest represents PR info in webhook. Merged tells a merged pull request
// from one closed without merging; both have action closed. FromFork is set by
// the decoders when the branch belongs to another repository than the one that
// the pull request is for.
type PullRequest struct {
	Head     Branch `json:"head"`
	State    string `json:"state"`
	Merged   bool   `json:"merged"`
	FromFork bool   `json:"-"`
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
		bodies:   bodyBudget{limit: maxBodiesBytes},
	}
}

// SetSecret sets the webhook secret for a provider. A provider without a secret
// rejects every request, so webhooks are never accepted unauthenticated.
func (s *Server) SetSecret(provider string, secret string) {
	s.secrets[provider] = secret
}

// canBeAuthentic reports whether the body can still decide if a request is
// authentic. It cannot when the provider has no secret, when the authentication
// header is missing, or when GitLab's token, which does not depend on the body,
// is wrong. The body of such a request is not kept.
func (s *Server) canBeAuthentic(provider string, r *http.Request) bool {
	secret, auth := s.secrets[provider], r.Header.Get(authHeaders[provider])
	if provider == providerGitLab {
		return secret != "" && verifyGitLabToken(auth, secret)
	}
	return secret != "" && auth != ""
}

// authHeaders names the header that carries each provider's signature or token.
var authHeaders = map[string]string{
	providerGitHub: "X-Hub-Signature-256",
	providerGitea:  "X-Gitea-Signature",
	providerGitLab: "X-Gitlab-Token",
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
		ok = VerifySignature(body, r.Header.Get(authHeaders[provider]), secret)
	case providerGitea:
		ok = verifyGiteaSignature(body, r.Header.Get(authHeaders[provider]), secret)
	case providerGitLab:
		ok = verifyGitLabToken(r.Header.Get(authHeaders[provider]), secret)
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

// Limits of one connection. Without them a client could hold a connection, and
// the part of a body that it sent, for as long as it likes. The write timeout
// also covers the read and the handler, which has handlerTimeout.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = readTimeout + handlerTimeout + 10*time.Second
	idleTimeout       = 60 * time.Second
	maxHeaderBytes    = 32 << 10
)

// Serve runs the git webhook server on addr until ctx is cancelled. It is meant
// to be added to the controller manager, so it stops when the manager does.
func (s *Server) Serve(ctx context.Context, addr string) error {
	s.SetupRoutes()
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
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

// maxBodyBytes caps a webhook request body. It is read before the request is
// authenticated, so without a cap anyone who reaches the endpoint could make
// the controller hold any amount of data. GitHub caps its payloads at 25 MiB.
const maxBodyBytes = 25 << 20

// maxBodiesBytes caps the memory of all request bodies together, well below the
// manager's default memory limit of 512Mi. It holds a payload of the largest
// size next to many of the usual few KiB.
const maxBodiesBytes = 96 << 20

// errBodyBudget reports that other requests hold all of maxBodiesBytes.
var errBodyBudget = errors.New("too many request bodies in memory")

// bodyBudget counts the memory that request bodies hold. Most of them are not
// authenticated yet, so without a limit on their sum a number of parallel
// uploads, each below maxBodyBytes, could exhaust the manager's memory.
type bodyBudget struct {
	limit int64
	used  atomic.Int64
}

// take reserves n bytes, or reports false when they do not fit.
func (b *bodyBudget) take(n int) bool {
	if b.used.Add(int64(n)) > b.limit {
		b.used.Add(-int64(n))
		return false
	}
	return true
}

// release gives back n bytes.
func (b *bodyBudget) release(n int) { b.used.Add(-int64(n)) }

// firstBodyBuffer is the size of the buffer that a body starts with.
const firstBodyBuffer = 8 << 10

// read returns all of r. The buffer grows with the data that arrived, not with
// the length that the client announced, so a client has to send what it makes
// the server hold. The caller releases the capacity of the returned slice, also
// when read fails.
func (b *bodyBudget) read(r io.Reader) ([]byte, error) {
	var buf []byte
	for {
		if len(buf) == cap(buf) {
			// The last step leaves room for one byte more than a
			// body may have, which is where MaxBytesReader reports
			// it.
			size := min(max(firstBodyBuffer, 2*cap(buf)), maxBodyBytes+1)
			if !b.take(size) {
				return buf, errBodyBudget
			}
			grown := make([]byte, len(buf), size)
			copy(grown, buf)
			b.release(cap(buf))
			buf = grown
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if errors.Is(err, io.EOF) {
			return buf, nil
		}
		if err != nil {
			return buf, err
		}
	}
}

// decoders turn the body of one event type into the event the handler takes.
// At most one is set; neither means the event type is ignored.
type decoders struct {
	push func([]byte) (*PushEvent, error)
	pr   func([]byte) (*PullRequestEvent, error)
}

func githubDecoders(eventType string) decoders {
	switch eventType {
	case "push":
		return decoders{push: decodeGitHubPush}
	case "pull_request":
		return decoders{pr: decodeGitHubPullRequest}
	}
	return decoders{}
}

func gitlabDecoders(eventType string) decoders {
	switch eventType {
	case "Push Hook":
		return decoders{push: decodeGitLabPush}
	case "Merge Request Hook":
		return decoders{pr: decodeGitLabMergeRequest}
	}
	return decoders{}
}

// giteaDecoders reads Gitea's events, which follow GitHub's payloads. Gitea
// reports a deleted branch with a separate delete event.
func giteaDecoders(eventType string) decoders {
	switch eventType {
	case "push":
		return decoders{push: decodeGitHubPush}
	case giteaEventDelete:
		return decoders{push: decodeGiteaDelete}
	case "pull_request":
		return decoders{pr: decodeGitHubPullRequest}
	}
	return decoders{}
}

// handleGitHub processes GitHub webhook events
func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	s.handleProvider(w, r, providerGitHub, "X-GitHub-Event", githubDecoders)
}

// handleGitLab processes GitLab webhook events
func (s *Server) handleGitLab(w http.ResponseWriter, r *http.Request) {
	s.handleProvider(w, r, providerGitLab, "X-GitLab-Event", gitlabDecoders)
}

// handleGitea processes Gitea webhook events
func (s *Server) handleGitea(w http.ResponseWriter, r *http.Request) {
	s.handleProvider(w, r, providerGitea, "X-Gitea-Event", giteaDecoders)
}

// handleProvider authenticates a provider's request, decodes its event with
// the decoders for the event type in header, and passes it to the provider's
// handler.
func (s *Server) handleProvider(w http.ResponseWriter, r *http.Request, provider, header string,
	pick func(string) decoders) {
	logger := log.Log.WithValues("provider", provider)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	defer func() { _ = r.Body.Close() }()
	var body []byte
	var err error
	if limited := http.MaxBytesReader(w, r.Body, maxBodyBytes); s.canBeAuthentic(provider, r) {
		body, err = s.bodies.read(limited)
		defer func() { s.bodies.release(cap(body)) }()
	} else {
		// authorize rejects it below without looking at the body.
		_, err = io.Copy(io.Discard, limited)
	}
	if err != nil {
		recordEvent(provider, expometrics.ResultError)
		if errors.Is(err, errBodyBudget) {
			logger.Info("Rejected webhook request, other request bodies hold the memory for them", "limit", maxBodiesBytes)
			http.Error(w, "Server busy", http.StatusServiceUnavailable)
			return
		}
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			logger.Info("Webhook request body too large", "limit", maxBodyBytes)
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		logger.Error(err, "Failed to read request body")
		http.Error(w, "Failed to read body", http.StatusBadRequest)
		return
	}

	if !s.authorize(w, provider, r, body) {
		return
	}

	// result is the outcome of this request. It is counted once, on return.
	result := expometrics.ResultIgnored
	defer func() { recordEvent(provider, result) }()

	eventType := r.Header.Get(header)
	logger = logger.WithValues("eventType", eventType)
	logger.Info("Received webhook event")

	handler, exists := s.handlers[provider]
	if !exists {
		logger.Info("No handler registered for provider")
		w.WriteHeader(http.StatusOK)
		return
	}

	d := pick(eventType)
	switch {
	case d.push != nil:
		event, err := d.push(body)
		if err != nil {
			logger.Error(err, "Failed to parse push event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid push event", http.StatusBadRequest)
			return
		}
		if event != nil {
			if err := handler.HandlePush(event); err != nil {
				logger.Error(err, "Failed to handle push event")
				result = expometrics.ResultError
				http.Error(w, "Handler error", http.StatusInternalServerError)
				return
			}
			result = expometrics.ResultAccepted
		}
	case d.pr != nil:
		event, err := d.pr(body)
		if err != nil {
			logger.Error(err, "Failed to parse pull request event")
			result = expometrics.ResultRejectedParse
			http.Error(w, "Invalid pull request event", http.StatusBadRequest)
			return
		}
		if err := handler.HandlePullRequest(event); err != nil {
			logger.Error(err, "Failed to handle pull request event")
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
