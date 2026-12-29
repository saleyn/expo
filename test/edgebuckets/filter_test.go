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
// Package edgebuckets tests the Lua filter of charts/expo-edge-buckets outside
// Envoy. The gateway end-to-end specs run it in Envoy.
package edgebuckets

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

const (
	bob      = "bob"      // A user ID.
	navigate = "navigate" // The Sec-Fetch-Mode of a page load.
)

const (
	userIDHeader     = "x-user-id"
	cookieAttributes = "; Path=/; Max-Age=60"
)

// stub is the part of Envoy's stream handle that the filter uses.
const stub = `
function new_handle(headers, metadata)
  local h = {cleared = 0}
  local names = {}
  function names:get(name) return headers[name] end
  function names:remove(name) headers[name] = nil end
  function names:add(name, value) headers[name] = value end
  function h:headers() return names end
  function h:clearRouteCache() self.cleared = self.cleared + 1; self.routed_with = headers["x-expo-bucket"] end
  local stored = {}
  function stored:set(ns, key, value) metadata[ns] = {[key] = value} end
  function stored:get(ns) return metadata[ns] end
  local info = {}
  function info:dynamicMetadata() return stored end
  function h:streamInfo() return info end
  return h
end
function exchange(headers)
  local metadata, response = {}, {}
  local request = new_handle(headers, metadata)
  local ok = pcall(envoy_on_request, request)
  envoy_on_response(new_handle(response, metadata))
  return request.routed_with or "", response["set-cookie"] or "", ok
end
`

// filter runs the Lua filter with the constants that the chart puts before it.
type filter struct {
	t *testing.T
	l *lua.LState
}

func newFilter(t *testing.T, header string) *filter {
	t.Helper()
	source, err := os.ReadFile("../../charts/expo-edge-buckets/files/filter.lua")
	if err != nil {
		t.Fatal(err)
	}
	l := lua.NewState()
	t.Cleanup(l.Close)
	constants := fmt.Sprintf("local USER_ID_HEADER = %q\nlocal COOKIE_ATTRIBUTES = %q\n", header, cookieAttributes)
	if err := l.DoString(constants + string(source) + stub); err != nil {
		t.Fatal(err)
	}
	return &filter{t, l}
}

// send returns the bucket that the route is picked with, or "", and the cookie
// that the response sets.
func (f *filter) send(headers map[string]string) (bucket, cookie string, ok bool) {
	f.t.Helper()
	table := f.l.NewTable()
	for name, value := range headers {
		table.RawSetString(name, lua.LString(value))
	}
	if err := f.l.CallByParam(lua.P{Fn: f.l.GetGlobal("exchange"), NRet: 3, Protect: true}, table); err != nil {
		f.t.Fatal(err)
	}
	defer f.l.Pop(3)
	return f.l.ToString(-3), f.l.ToString(-2), f.l.ToBool(-1)
}

func (f *filter) bucketOf(id string) string {
	f.t.Helper()
	bucket, _, _ := f.send(map[string]string{userIDHeader: id})
	return bucket
}

func TestHashIgnoresCaseAndSpaces(t *testing.T) {
	f := newFilter(t, userIDHeader)
	want := f.bucketOf("bob@example.com")
	if len(want) != 2 {
		t.Fatalf("bucket = %q, want two digits", want)
	}
	for _, id := range []string{"Bob@example.com", "BOB@EXAMPLE.COM", "  bob@example.com\t"} {
		if got := f.bucketOf(id); got != want {
			t.Errorf("%q has bucket %s, want %s", id, got, want)
		}
	}
	if got := f.bucketOf("  "); got != "" {
		t.Errorf("a blank ID has bucket %s", got)
	}
}

// TestHashSpreadsIDs checks the shares of 10,000 IDs in several formats. The
// limits of the first 10 buckets are those of the specification; those of a
// single bucket, about 100 IDs, are 5 standard deviations.
func TestHashSpreadsIDs(t *testing.T) {
	f := newFilter(t, userIDHeader)
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // The IDs only have to repeat.
	for name, id := range map[string]func(int) string{
		"emails":  func(i int) string { return fmt.Sprintf("user%d@example.com", i) },
		"numbers": func(i int) string { return fmt.Sprint(100000 + i) },
		"uuids": func(int) string {
			a, b := random.Uint64(), random.Uint64()
			return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", a>>32, a>>16&0xffff, a&0xffff, b>>48, b&0xffffffffffff)
		},
	} {
		count := map[string]int{}
		first := 0
		for i := range 10000 {
			bucket := f.bucketOf(id(i))
			count[bucket]++
			if bucket < "10" {
				first++
			}
		}
		if first < 900 || first > 1100 {
			t.Errorf("%s: buckets 00 to 09 have %d of 10,000 IDs", name, first)
		}
		if len(count) != 100 {
			t.Errorf("%s: %d buckets are in use", name, len(count))
		}
		for bucket, n := range count {
			if n < 50 || n > 150 {
				t.Errorf("%s: bucket %s has %d IDs, want about 100", name, bucket, n)
			}
		}
	}
}

func TestSources(t *testing.T) {
	f := newFilter(t, userIDHeader)
	ofBob := f.bucketOf(bob)
	if ofBob == "37" {
		t.Fatal("choose an ID with another bucket than the cookie")
	}
	const page, id, cookie, forged = "sec-fetch-mode", userIDHeader, "cookie", "x-expo-bucket"
	for _, tc := range []struct {
		name      string
		headers   map[string]string
		bucket    string
		setCookie bool
	}{
		{"nothing", map[string]string{}, "", false},
		{"ID", map[string]string{id: bob}, ofBob, false},
		{"cookie before ID", map[string]string{id: bob, cookie: "a=1; expo-bucket=37; b=2"}, "37", false},
		{"cookie on a page load", map[string]string{cookie: "expo-bucket=37", page: navigate}, "37", false},
		{"invalid cookie", map[string]string{id: bob, cookie: "expo-bucket=370"}, ofBob, false},
		{"cookie with another name", map[string]string{cookie: "my-expo-bucket=37"}, "", false},
		{"page load with an ID", map[string]string{id: bob, page: navigate}, ofBob, true},
		{"forged header", map[string]string{forged: "37"}, "", false},
		{"forged header with an ID", map[string]string{forged: "37", id: bob}, ofBob, false},
		{"other fetch", map[string]string{page: "cors"}, "", false},
	} {
		bucket, set, ok := f.send(tc.headers)
		want := ""
		if tc.setCookie {
			want = "expo-bucket=" + tc.bucket + cookieAttributes
		}
		if !ok || bucket != tc.bucket || set != want {
			t.Errorf("%s: bucket %q, cookie %q, ok %v; want %q and %q", tc.name, bucket, set, ok, tc.bucket, want)
		}
	}

	bucket, set, _ := f.send(map[string]string{page: navigate, "x-request-id": "0b0a-1"})
	if len(bucket) != 2 || !strings.HasPrefix(set, "expo-bucket="+bucket+";") {
		t.Errorf("first visit: bucket %q, cookie %q", bucket, set)
	}
}

// TestFailureDropsForgedHeader breaks the filter after its first step. The route
// must have been picked again without the client's value by then.
func TestFailureDropsForgedHeader(t *testing.T) {
	f := newFilter(t, userIDHeader)
	if err := f.l.DoString(`string.gmatch = function() error("broken") end`); err != nil {
		t.Fatal(err)
	}
	bucket, set, ok := f.send(map[string]string{"x-expo-bucket": "37", "cookie": "expo-bucket=37"})
	if ok || bucket != "" || set != "" {
		t.Errorf("ok %v, bucket %q, cookie %q; want a failure without a bucket", ok, bucket, set)
	}
}

func TestWithoutUserIDHeader(t *testing.T) {
	f := newFilter(t, "")
	if bucket, _, ok := f.send(map[string]string{userIDHeader: bob}); !ok || bucket != "" {
		t.Errorf("bucket %q, ok %v; want none", bucket, ok)
	}
}
