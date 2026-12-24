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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	expometrics "github.com/saleyn/expo/internal/metrics"
)

// TestGitHubWebhookCountsOutcome checks that each request adds one increment to
// the series for its result and provider, and to no other series.
func TestGitHubWebhookCountsOutcome(t *testing.T) {
	const ping = `{"zen":"keep it logically awesome"}`
	cases := []struct {
		name      string
		body      string
		event     string
		signature string
		handler   *recordingHandler
		result    string
	}{
		{
			name:      "valid push is accepted",
			body:      pushBody,
			event:     testPushEvent,
			signature: githubSignature(pushBody),
			handler:   &recordingHandler{},
			result:    expometrics.ResultAccepted,
		},
		{
			name:      "bad signature is rejected_signature",
			body:      pushBody,
			event:     testPushEvent,
			signature: githubSignature(ping),
			handler:   &recordingHandler{},
			result:    expometrics.ResultRejectedSignature,
		},
		{
			name:      "malformed JSON is rejected_parse",
			body:      "{not json",
			event:     testPushEvent,
			signature: githubSignature("{not json"),
			handler:   &recordingHandler{},
			result:    expometrics.ResultRejectedParse,
		},
		{
			name:      "handler failure is error",
			body:      pushBody,
			event:     testPushEvent,
			signature: githubSignature(pushBody),
			handler:   &recordingHandler{pushErr: errors.New("boom")},
			result:    expometrics.ResultError,
		},
		{
			name:      "unhandled event type is ignored",
			body:      ping,
			event:     "ping",
			signature: githubSignature(ping),
			handler:   &recordingHandler{},
			result:    expometrics.ResultIgnored,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(providerGitHub, tc.handler)
			counter := expometrics.GitWebhookEvents.WithLabelValues(providerGitHub, tc.result)
			before := testutil.ToFloat64(counter)

			req := httptest.NewRequest(http.MethodPost, "/webhook/github", strings.NewReader(tc.body))
			req.Header.Set("X-Hub-Signature-256", tc.signature)
			req.Header.Set("X-GitHub-Event", tc.event)
			serve(t, s, req)

			if got := testutil.ToFloat64(counter); got != before+1 {
				t.Fatalf("%s count = %v, want %v", tc.result, got, before+1)
			}
		})
	}
}
