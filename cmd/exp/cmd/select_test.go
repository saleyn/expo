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

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	backendNginx   = "nginx"
	backendGateway = "gateway"
	trafficFlag    = "--traffic"
	hostFlag       = "--host"
)

// TestLintSelectByHeader checks every rule that lint has for selectByHeader, on
// files as users write them.
func TestLintSelectByHeader(t *testing.T) {
	saved := lintTrafficBackend
	t.Cleanup(func() { lintTrafficBackend = saved })
	lintTrafficBackend = backendGateway
	const split = "traffic: split\nhost: api.example.com\n"
	for _, tc := range []struct{ name, body, want string }{ // want "" is no issue
		{"split mode", "name: a\n" + split, ""},
		{"traffic none", "name: a\n", warningPrefix + "spec.selectByHeader is ignored unless"},
		{"synced", "name: a\nmode: synced\nimage: app:1\n" + split, "spec.selectByHeader is not supported in synced mode"},
		{"reserved name", "name: production\n" + split, "chooses production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.yaml")
			body := "branch: feature/a\nselectByHeader: true\n" + tc.body
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			issues, _, err := lintFileWith(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			found := ""
			for _, issue := range issues {
				if strings.Contains(issue, "selectByHeader") {
					found += issue
				}
			}
			if (found == "") != (tc.want == "") || !strings.Contains(found, strings.TrimPrefix(tc.want, warningPrefix)) ||
				strings.HasPrefix(tc.want, warningPrefix) != strings.HasPrefix(found, warningPrefix) {
				t.Errorf("issues = %q, want %q", issues, tc.want)
			}
		})
	}
}

// TestLintSplitBy checks every rule that lint has for splitBy.
func TestLintSplitBy(t *testing.T) {
	saved := lintTrafficBackend
	t.Cleanup(func() { lintTrafficBackend = saved })
	const split = "traffic: split\nhost: api.example.com\n"
	for _, tc := range []struct{ name, backend, body, want string }{
		{"user", backendGateway, split + "splitBy: user\n", ""},
		{"request on nginx", backendNginx, split + "splitBy: request\n", ""},
		{"user on nginx", backendNginx, split + "splitBy: user\n", "not supported by the nginx traffic backend"},
		{"another value", backendGateway, split + "splitBy: session\n", "must be request or user"},
		{"traffic none", backendGateway, "splitBy: user\n", "is ignored unless"},
		{"synced", backendGateway, split + "splitBy: user\nmode: synced\nimage: app:1\n", "not supported in synced mode"},
	} {
		lintTrafficBackend = tc.backend
		path := filepath.Join(t.TempDir(), "a.yaml")
		if err := os.WriteFile(path, []byte("branch: feature/a\n"+tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		issues, _, err := lintFileWith(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := strings.Join(issues, "\n")
		if strings.Contains(found, "splitBy") != (tc.want != "") || !strings.Contains(found, tc.want) {
			t.Errorf("%s: issues = %q, want %q", tc.name, issues, tc.want)
		}
	}
}

func TestGlobalsCannotSetSelectByHeader(t *testing.T) {
	_, err := globalsFromTop(map[string]any{keyGlobals: map[string]any{"selectByHeader": true}})
	if err == nil || !strings.Contains(err.Error(), "selectByHeader") {
		t.Errorf("error = %v, want one that names selectByHeader", err)
	}
}

// TestCreateSelectByHeader checks that the flag reaches the spec: only then does
// the dry run refuse the reserved name.
func TestCreateSelectByHeader(t *testing.T) {
	cmd := NewCreateCmd()
	cmd.SetArgs([]string{experimentalv1.SelectProduction, trafficFlag, trafficSplit, hostFlag, applyTestHost, dryRunFlag,
		"--select-by-header"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "dry-run failed") {
		t.Errorf("error = %v, want the reserved name refused", err)
	}
	cmd = NewCreateCmd()
	cmd.SetArgs([]string{experimentalv1.SelectProduction, trafficFlag, trafficSplit, hostFlag, applyTestHost, dryRunFlag})
	if err := cmd.Execute(); err != nil {
		t.Errorf("without the flag: %v", err)
	}
}

func TestCreateSplitBy(t *testing.T) {
	for value, valid := range map[string]bool{"user": true, "request": true, "session": false} {
		cmd := NewCreateCmd()
		cmd.SetArgs([]string{"feature/b", trafficFlag, trafficSplit, hostFlag, applyTestHost, dryRunFlag,
			"--split-by", value})
		if err := cmd.Execute(); (err == nil) != valid {
			t.Errorf("--split-by %s: error = %v", value, err)
		}
	}
}

// TestLintRouter checks every rule that lint has for router.
func TestLintRouter(t *testing.T) {
	saved := lintTrafficBackend
	t.Cleanup(func() { lintTrafficBackend = saved })
	const split = "traffic: split\nhost: api.example.com\n"
	const external = split + "router: external\n"
	const refused = "cannot be set with router: external"
	for _, tc := range []struct {
		name, backend, body, want string
		warning                   bool
	}{
		{"external", "", external, "", false},
		{"external on nginx", backendNginx, external, "", false},
		{"another value", "", split + "router: gateway\n", "must be external or unset", false},
		{"outside split", "", "router: external\n", "spec.router is ignored unless", true},
		{modeSynced, "", external + "mode: synced\nimage: app:1\n", "not supported in synced mode", false},
		{"match", "", external + "match:\n  cookie: beta\n", "spec.match " + refused, false},
		{"splitBy", backendGateway, external + "splitBy: user\n", "spec.splitBy: user " + refused, false},
		{"selectByHeader", backendGateway, external + "selectByHeader: true\n", "spec.selectByHeader " + refused, false},
		{"experimentGroup", "", external + "experimentGroup: shop\n", "spec.experimentGroup " + refused, false},
		{"match without router", "", split + "match:\n  cookie: beta\n", "", false},
	} {
		lintTrafficBackend = tc.backend
		path := filepath.Join(t.TempDir(), "a.yaml")
		if err := os.WriteFile(path, []byte("branch: feature/a\n"+tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		issues, _, err := lintFileWith(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, issue := range issues {
			if strings.Contains(issue, "router") || strings.Contains(issue, "match") {
				found = append(found, issue)
			}
		}
		if tc.want == "" {
			if len(found) != 0 {
				t.Errorf("%s: issues = %q, want none", tc.name, found)
			}
			continue
		}
		if len(found) != 1 || !strings.Contains(found[0], tc.want) ||
			strings.HasPrefix(found[0], warningPrefix) != tc.warning {
			t.Errorf("%s: issues = %q, want %q (warning: %v)", tc.name, found, tc.want, tc.warning)
		}
	}
}

func TestCreateRouter(t *testing.T) {
	for value, valid := range map[string]bool{"external": true, "gateway": false} {
		cmd := NewCreateCmd()
		cmd.SetArgs([]string{"feature/b", trafficFlag, trafficSplit, hostFlag, applyTestHost, dryRunFlag,
			"--router", value})
		if err := cmd.Execute(); (err == nil) != valid {
			t.Errorf("--router %s: error = %v", value, err)
		}
	}
}

func TestApplyFileSetsRouter(t *testing.T) {
	file, err := ParseApplyFile([]byte("branch: feature/b\ntraffic: split\nhost: api.example.com\nrouter: external\n"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := BuildExperiment(file, "default")
	if err != nil || exp.Spec.Router != experimentalv1.RouterExternal {
		t.Errorf("router = %q, error = %v", exp.Spec.Router, err)
	}
}
