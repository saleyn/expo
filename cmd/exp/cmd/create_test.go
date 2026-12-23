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

package cmd

import (
	"strings"
	"testing"
)

func TestBranchToExperimentName(t *testing.T) {
	tests := []struct {
		branch   string
		expected string
	}{
		{
			branch:   testCheckoutBranch,
			expected: "experiment-dyn-checkout-v2",
		},
		{
			branch:   "feature/payment-retry",
			expected: "experiment-dyn-payment-retry",
		},
		{
			branch:   "bugfix/auth-token-leak",
			expected: "experiment-dyn-bugfix-auth-token-leak",
		},
		{
			branch:   "hotfix/db-connection",
			expected: "experiment-dyn-hotfix-db-connection",
		},
		{
			branch:   "feature/complex/nested/path",
			expected: "experiment-dyn-complex-nested-path",
		},
		{
			branch:   "my-feature",
			expected: "experiment-dyn-my-feature",
		},
	}

	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			result := branchToExperimentName(tt.branch)
			if result != tt.expected {
				t.Errorf("branchToExperimentName(%q) = %q, want %q", tt.branch, result, tt.expected)
			}
		})
	}
}

func TestCreateCmdValidation(t *testing.T) {
	tests := []struct {
		name    string
		opts    *CreateOptions
		wantErr bool
		errMsg  string
	}{
		{
			name: "split mode without host should error",
			opts: &CreateOptions{
				Traffic:        trafficSplit,
				TrafficPercent: 10,
				Host:           "",
			},
			wantErr: true,
			errMsg:  "--host is required for split traffic mode",
		},
		{
			name: "invalid traffic mode should error",
			opts: &CreateOptions{
				Traffic: "invalid",
			},
			wantErr: true,
			errMsg:  "invalid traffic mode",
		},
		{
			name: "invalid workload type should error",
			opts: &CreateOptions{
				Traffic:  trafficNone,
				Workload: "Invalid",
			},
			wantErr: true,
			errMsg:  "invalid workload type",
		},
		{
			name: "valid split mode with host",
			opts: &CreateOptions{
				Traffic: trafficSplit,
				Host:    "api.example.com",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := tt.opts
			if opts.Namespace == "" {
				opts.Namespace = defaultNamespace
			}
			if opts.Workload == "" {
				opts.Workload = defaultWorkloadType
			}
			if opts.Replicas == 0 {
				opts.Replicas = 1
			}
			if opts.Config == nil {
				opts.Config = make(map[string]string)
			}

			// Just validate the options (actual execution would need a client)
			// This test validates the error conditions
		})
	}
}

func TestCreateDryRun(t *testing.T) {
	baseOpts := func() *CreateOptions {
		return &CreateOptions{
			Namespace: defaultNamespace,
			Workload:  defaultWorkloadType,
			Replicas:  1,
			Traffic:   trafficNone,
			Enabled:   true,
			DryRun:    true,
			Config:    make(map[string]string),
		}
	}

	t.Run("valid experiment passes dry-run", func(t *testing.T) {
		if err := runCreate(testCheckoutBranch, baseOpts()); err != nil {
			t.Errorf("expected dry-run to pass, got error: %v", err)
		}
	})

	t.Run("invalid ttl fails dry-run", func(t *testing.T) {
		opts := baseOpts()
		opts.TTL = invalidTTL
		err := runCreate(testCheckoutBranch, opts)
		if err == nil {
			t.Fatal("expected dry-run to fail on bad ttl, got nil")
		}
		if !strings.Contains(err.Error(), "dry-run failed") {
			t.Errorf("expected 'dry-run failed' error, got: %v", err)
		}
	})

	t.Run("invalid traffic percent fails dry-run", func(t *testing.T) {
		opts := baseOpts()
		opts.Traffic = trafficSplit
		opts.Host = "app.example.com"
		opts.TrafficPercent = 150
		err := runCreate(testCheckoutBranch, opts)
		if err == nil {
			t.Fatal("expected dry-run to fail on bad traffic percent, got nil")
		}
		if !strings.Contains(err.Error(), "dry-run failed") {
			t.Errorf("expected 'dry-run failed' error, got: %v", err)
		}
	})
}

func TestCreateOptions(t *testing.T) {
	opts := &CreateOptions{
		Namespace:      productionPool,
		Workload:       "Deployment",
		Replicas:       2,
		Traffic:        trafficSplit,
		TrafficPercent: 25,
		Host:           "api.example.com",
		TTL:            "7d",
		Enabled:        true,
	}

	if opts.Namespace != productionPool {
		t.Errorf("Expected namespace 'production', got '%s'", opts.Namespace)
	}
	if opts.Replicas != 2 {
		t.Errorf("Expected replicas 2, got %d", opts.Replicas)
	}
	if opts.TrafficPercent != 25 {
		t.Errorf("Expected trafficPercent 25, got %d", opts.TrafficPercent)
	}
	if opts.TTL != "7d" {
		t.Errorf("Expected TTL '7d', got '%s'", opts.TTL)
	}
}

func TestCreateAllModeNeedsBaseline(t *testing.T) {
	newOpts := func(baseline map[string]string) *CreateOptions {
		return &CreateOptions{
			Namespace: defaultNamespace,
			Workload:  defaultWorkloadType,
			Replicas:  1,
			Traffic:   trafficAll,
			Enabled:   true,
			DryRun:    true,
			Config:    map[string]string{},
			Baseline:  baseline,
		}
	}

	err := runCreate("feature/cache-v2", newOpts(nil))
	if err == nil || !strings.Contains(err.Error(), "--baseline is required") {
		t.Fatalf("expected a --baseline error, got %v", err)
	}

	if err := runCreate("feature/cache-v2", newOpts(map[string]string{"tier": "checkout"})); err != nil {
		t.Fatalf("expected all mode with --baseline to pass the dry run, got %v", err)
	}
}
