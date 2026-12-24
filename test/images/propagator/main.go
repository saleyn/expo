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
// Command propagator is the test application of the tag propagation e2e specs.
//
// It answers /hostname with its pod name. Any other path is a chain step: when
// CALL_URL is set it calls CALL_URL/hostname with the Host header CALL_HOST and
// answers "<own name> -> <downstream answer>". A step forwards the carrier the
// way a propagating service does: it copies the baggage header, and it promotes
// the group from baggage into the x-expo-group header, which the next hop's
// Gateway routes on. With DROP_CARRIER=true it forwards nothing, as a
// non-propagating service does.
package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	headerGroup   = "x-expo-group"
	headerBaggage = "baggage"
	groupEntry    = "expo.group="
)

// groupOf returns the experiment group of a request: the promoted header when
// it is set, otherwise the expo.group entry of baggage. A baggage member may
// carry properties after ';', which are ignored.
func groupOf(h http.Header) string {
	if g := h.Get(headerGroup); g != "" {
		return g
	}
	for member := range strings.SplitSeq(h.Get(headerBaggage), ",") {
		entry, _, _ := strings.Cut(strings.TrimSpace(member), ";")
		if g, ok := strings.CutPrefix(entry, groupEntry); ok {
			return g
		}
	}
	return ""
}

// app answers with its pod name, and calls a downstream step when it has one.
type app struct {
	name   string
	call   string
	host   string
	drop   bool
	client *http.Client
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if a.call == "" || r.URL.Path == "/hostname" {
		_, _ = fmt.Fprintln(w, a.name)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, a.call+"/hostname", nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	req.Host = a.host
	if !a.drop {
		if g := groupOf(r.Header); g != "" {
			req.Header.Set(headerGroup, g)
		}
		if b := r.Header.Get(headerBaggage); b != "" {
			req.Header.Set(headerBaggage, b)
		}
	}
	resp, err := a.client.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	_, _ = fmt.Fprintf(w, "%s -> %s\n", a.name, strings.TrimSpace(string(body)))
}

func main() {
	name, err := os.Hostname()
	if err != nil {
		log.Fatalf("Could not read the pod name: %v", err)
	}
	a := &app{
		name:   name,
		call:   os.Getenv("CALL_URL"),
		host:   os.Getenv("CALL_HOST"),
		drop:   os.Getenv("DROP_CARRIER") == "true",
		client: &http.Client{Timeout: 10 * time.Second},
	}
	srv := &http.Server{Addr: ":8080", Handler: a, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
