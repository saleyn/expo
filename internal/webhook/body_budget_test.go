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
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/prometheus/client_golang/prometheus/testutil"

	expometrics "github.com/saleyn/expo/internal/metrics"
)

func TestBodyBudgetReadsWholeBodies(t *testing.T) {
	for _, size := range []int{0, 1, firstBodyBuffer - 1, firstBodyBuffer, firstBodyBuffer + 1, 3*firstBodyBuffer + 5} {
		b := bodyBudget{limit: maxBodiesBytes}
		want := bytes.Repeat([]byte("x"), size)
		got, err := b.read(iotest.HalfReader(bytes.NewReader(want)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("size %d: read %d bytes, %v", size, len(got), err)
		}
		if used := b.used.Load(); used != int64(cap(got)) {
			t.Errorf("size %d: %d bytes reserved for a buffer of %d", size, used, cap(got))
		}
		b.release(cap(got))
		if used := b.used.Load(); used != 0 {
			t.Errorf("size %d: %d bytes still reserved", size, used)
		}
	}
}

func TestBodyBudgetReleasesAfterFailures(t *testing.T) {
	b := bodyBudget{limit: 3 * firstBodyBuffer}
	for name, r := range map[string]io.Reader{
		"over the budget": strings.NewReader(strings.Repeat("x", 4*firstBodyBuffer)),
		"broken":          iotest.TimeoutReader(iotest.OneByteReader(strings.NewReader("xyz"))),
	} {
		body, err := b.read(r)
		if err == nil || errors.Is(err, errBodyBudget) != (name == "over the budget") {
			t.Errorf("%s: err = %v", name, err)
		}
		b.release(cap(body))
		if used := b.used.Load(); used != 0 {
			t.Errorf("%s: %d bytes still reserved", name, used)
		}
	}
}

// signedPush returns a GitHub push request that reaches the handler.
func signedPush(body io.Reader, signature string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/webhook/github", body)
	req.Header.Set("X-GitHub-Event", testPushEvent)
	req.Header.Set("X-Hub-Signature-256", signature)
	return req
}

// TestParallelUploadsShareTheBudget holds several uploads open that carry a
// signature, which cannot be checked before the end of the body. Together they
// must not pass the budget, and once they end requests are served again.
func TestParallelUploadsShareTheBudget(t *testing.T) {
	h := &recordingHandler{}
	s := newTestServer(providerGitHub, h)
	s.bodies.limit = 4 * firstBodyBuffer

	const uploads = 4
	done := make(chan int, uploads)
	writers := make([]*io.PipeWriter, 0, uploads)
	for range uploads {
		r, w := io.Pipe()
		writers = append(writers, w)
		go func() {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, signedPush(r, "sha256=forged"))
			done <- rec.Code
		}()
		// The write returns when the server has read it all.
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if used := s.bodies.used.Load(); used != s.bodies.limit {
		t.Errorf("%d bytes reserved, want the whole budget of %d", used, s.bodies.limit)
	}

	counter := expometrics.GitWebhookEvents.WithLabelValues(providerGitHub, expometrics.ResultError)
	before := testutil.ToFloat64(counter)
	request := func() *http.Request { return signedPush(strings.NewReader(pushBody), githubSignature(pushBody)) }
	expectStatus(t, serve(t, s, request()), http.StatusServiceUnavailable)
	if testutil.ToFloat64(counter) != before+1 {
		t.Error("the refused request was not counted as an error")
	}

	for _, w := range writers {
		_ = w.Close()
	}
	for range uploads {
		if code := <-done; code != http.StatusUnauthorized {
			t.Errorf("forged upload: status %d, want 401", code)
		}
	}
	expectStatus(t, serve(t, s, request()), http.StatusOK)
	if used := s.bodies.used.Load(); used != 0 || h.pushes != 1 {
		t.Errorf("%d bytes still reserved, %d pushes; want 0 and 1", used, h.pushes)
	}
}

// TestHopelessRequestsHoldNoMemory checks that a body which cannot make its
// request authentic is not kept, so it passes even without any budget.
func TestHopelessRequestsHoldNoMemory(t *testing.T) {
	for _, tc := range []struct{ provider, header, value string }{
		{providerGitHub, "", ""},
		{providerGitea, "", ""},
		{providerGitLab, "", ""},
		{providerGitLab, "X-Gitlab-Token", "wrong"},
	} {
		s := newTestServer(providerGitHub, nil)
		s.bodies.limit = 0
		req := httptest.NewRequest(http.MethodPost, "/webhook/"+tc.provider, strings.NewReader(pushBody))
		if tc.header != "" {
			req.Header.Set(tc.header, tc.value)
		}
		expectStatus(t, serve(t, s, req), http.StatusUnauthorized)
	}
	s := NewServer() // Without secrets nothing can be authentic.
	s.SetupRoutes()
	s.bodies.limit = 0
	expectStatus(t, serve(t, s, signedPush(strings.NewReader(pushBody), githubSignature(pushBody))), http.StatusUnauthorized)
}
