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
package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// downstream records the carrier headers and host of the requests it gets.
// entryName names the entry app in the tests.
const (
	entryName = "entry-1"
	leafHost  = "leaf.example.test"
)

func downstream(t *testing.T, got *http.Header, host *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = r.Header.Clone()
		*host = r.Host
		_, _ = fmt.Fprintln(w, "leaf-1")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serve(t *testing.T, a *app, path string, header http.Header) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header = header
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestLeafAnswersItsName(t *testing.T) {
	a := &app{name: "leaf-1", client: http.DefaultClient}
	if got := serve(t, a, "/hostname", nil); got != "leaf-1\n" {
		t.Fatalf("/hostname = %q, want the pod name", got)
	}
	if got := serve(t, a, "/", nil); got != "leaf-1\n" {
		t.Fatalf("/ without a downstream = %q, want the pod name", got)
	}
}

func TestStepForwardsCarrierAndPromotesGroup(t *testing.T) {
	var got http.Header
	var host string
	ds := downstream(t, &got, &host)
	a := &app{name: entryName, call: ds.URL, host: leafHost, client: http.DefaultClient}

	in := http.Header{}
	in.Set("baggage", "other=1,expo.group=checkout-v2;prop=x")
	if got := serve(t, a, "/", in); got != "entry-1 -> leaf-1\n" {
		t.Fatalf("answer = %q, want the entry and the leaf", got)
	}
	if v := got.Get("x-expo-group"); v != "checkout-v2" {
		t.Fatalf("downstream x-expo-group = %q, want the group promoted from baggage", v)
	}
	if v := got.Get("baggage"); v != "other=1,expo.group=checkout-v2;prop=x" {
		t.Fatalf("downstream baggage = %q, want it copied unchanged", v)
	}
	if host != leafHost {
		t.Fatalf("downstream Host = %q, want CALL_HOST", host)
	}
}

func TestStepKeepsPromotedHeader(t *testing.T) {
	var got http.Header
	var host string
	ds := downstream(t, &got, &host)
	a := &app{name: entryName, call: ds.URL, host: leafHost, client: http.DefaultClient}

	in := http.Header{}
	in.Set("x-expo-group", "checkout-v2")
	in.Set("baggage", "expo.group=checkout-v2")
	serve(t, a, "/", in)
	if v := got.Get("x-expo-group"); v != "checkout-v2" {
		t.Fatalf("downstream x-expo-group = %q, want checkout-v2", v)
	}
}

func TestStepWithoutCarrierForwardsNothing(t *testing.T) {
	var got http.Header
	var host string
	ds := downstream(t, &got, &host)
	a := &app{name: entryName, call: ds.URL, host: leafHost, client: http.DefaultClient}

	serve(t, a, "/", http.Header{})
	if v := got.Get("x-expo-group"); v != "" {
		t.Fatalf("downstream x-expo-group = %q, want none", v)
	}
	if v := got.Get("baggage"); v != "" {
		t.Fatalf("downstream baggage = %q, want none", v)
	}
}

func TestDroppingStepForwardsNothing(t *testing.T) {
	var got http.Header
	var host string
	ds := downstream(t, &got, &host)
	a := &app{name: entryName, call: ds.URL, host: leafHost, drop: true, client: http.DefaultClient}

	in := http.Header{}
	in.Set("x-expo-group", "checkout-v2")
	in.Set("baggage", "expo.group=checkout-v2")
	serve(t, a, "/", in)
	if v := got.Get("x-expo-group"); v != "" {
		t.Fatalf("a dropping step forwarded x-expo-group = %q", v)
	}
	if v := got.Get("baggage"); v != "" {
		t.Fatalf("a dropping step forwarded baggage = %q", v)
	}
}

func TestGroupOf(t *testing.T) {
	cases := []struct {
		name    string
		header  string
		baggage string
		want    string
	}{
		{"promoted header wins", "a", "expo.group=b", "a"},
		{"entry in baggage", "", "expo.group=g", "g"},
		{"entry after other members", "", "x=1, expo.group=g", "g"},
		{"properties are ignored", "", "expo.group=g;p=1", "g"},
		{"no entry", "", "x=1", ""},
		{"empty", "", "", ""},
	}
	for _, tc := range cases {
		h := http.Header{}
		if tc.header != "" {
			h.Set("x-expo-group", tc.header)
		}
		if tc.baggage != "" {
			h.Set("baggage", tc.baggage)
		}
		if got := groupOf(h); got != tc.want {
			t.Errorf("%s: groupOf = %q, want %q", tc.name, got, tc.want)
		}
	}
}
