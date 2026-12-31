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
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestValidateFlagsChecksTrafficCap(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{nil, true},
		{[]string{"--max-traffic-percent=1"}, true},
		{[]string{"--max-traffic-percent=100"}, true},
		{[]string{"--max-traffic-percent=0"}, false},
		{[]string{"--max-traffic-percent=101"}, false},
	} {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		f := bindFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if err := validateFlags(f); (err == nil) != tc.ok {
			t.Errorf("validateFlags(%v) = %v, want ok %v", tc.args, err, tc.ok)
		}
	}
}

func TestPolicyFlagsAreParsed(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := bindFlags(fs)
	if err := fs.Parse([]string{"--allowed-image-registries=ghcr.io/team,registry.example.com",
		"--max-traffic-percent=25", "--drop-baseline-service-account"}); err != nil {
		t.Fatal(err)
	}
	if f.allowedImageRegistries != "ghcr.io/team,registry.example.com" || f.maxTrafficPercent != 25 || !f.dropBaselineSA {
		t.Errorf("flags = %q, %d, %v", f.allowedImageRegistries, f.maxTrafficPercent, f.dropBaselineSA)
	}
}

// TestMainExitsOnInvalidFlags runs main in a child process, since main exits
// the process when a flag is out of range.
func TestMainExitsOnInvalidFlags(t *testing.T) {
	if os.Getenv(childEnv) == "1" {
		os.Args = []string{"manager", "--max-traffic-percent=0"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsOnInvalidFlags$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("child exit = %v, want exit status 2", err)
	}
}

// TestGitWebhookServerRunsOnEveryReplica checks that the git webhook server
// does not wait for the leader lease, since its Service routes deliveries to
// every replica.
func TestGitWebhookServerRunsOnEveryReplica(t *testing.T) {
	ran := false
	r := everyReplica(func(context.Context) error { ran = true; return nil })
	if r.NeedLeaderElection() {
		t.Error("the git webhook server waits for the leader lease")
	}
	if err := r.Start(context.Background()); err != nil || !ran {
		t.Errorf("Start = %v, ran %v", err, ran)
	}
}

func TestAllowBaselineClaimsFlag(t *testing.T) {
	for _, args := range [][]string{nil, {"--allow-baseline-claims"}} {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		f := bindFlags(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		if want := len(args) > 0; f.allowBaselineClaims != want {
			t.Errorf("args %v: allowBaselineClaims = %v, want %v", args, f.allowBaselineClaims, want)
		}
	}
}

// TestDefaultHostTrafficPercent checks that the default budget of a host is 20 and
// can be set from 0 to 50.
func TestDefaultHostTrafficPercent(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		want  int
		valid bool
	}{
		{nil, 20, true},
		{[]string{"--default-host-traffic-percent=5"}, 5, true},
		{[]string{"--default-host-traffic-percent=0"}, 0, true},
		{[]string{"--default-host-traffic-percent=50"}, 50, true},
		{[]string{"--default-host-traffic-percent=51"}, 51, false},
		{[]string{"--default-host-traffic-percent=-1"}, -1, false},
	} {
		fs := flag.NewFlagSet("manager", flag.ContinueOnError)
		f := bindFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if f.hostTrafficPercent != tc.want {
			t.Errorf("%v: hostTrafficPercent = %d, want %d", tc.args, f.hostTrafficPercent, tc.want)
		}
		if err := validateFlags(f); (err == nil) != tc.valid {
			t.Errorf("%v: validateFlags = %v, want valid %t", tc.args, err, tc.valid)
		}
	}
}

// TestExternalRouterDrain checks the default drain time and that it cannot be
// negative.
func TestExternalRouterDrain(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		want  time.Duration
		valid bool
	}{
		{nil, 30 * time.Second, true},
		{[]string{"--external-router-drain=2m"}, 2 * time.Minute, true},
		{[]string{"--external-router-drain=0s"}, 0, true},
		{[]string{"--external-router-drain=-1s"}, -time.Second, false},
	} {
		fs := flag.NewFlagSet("manager", flag.ContinueOnError)
		f := bindFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if f.externalRouterDrain != tc.want {
			t.Errorf("%v: externalRouterDrain = %s, want %s", tc.args, f.externalRouterDrain, tc.want)
		}
		err := validateFlags(f)
		if (err == nil) != tc.valid || (err != nil && !strings.Contains(err.Error(), "--external-router-drain")) {
			t.Errorf("%v: validateFlags = %v, want valid %t", tc.args, err, tc.valid)
		}
	}
}
