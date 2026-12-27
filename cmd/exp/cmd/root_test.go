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
	"testing"

	"github.com/spf13/cobra"
)

func TestRootCmd(t *testing.T) {
	cmd := NewRootCmd()

	if cmd == nil {
		t.Fatal("NewRootCmd returned nil")
	}

	if cmd.Use != "expo" {
		t.Errorf("Expected Use='expo', got '%s'", cmd.Use)
	}

	// Check subcommands are registered
	subcommands := map[string]bool{
		"create":      false,
		"list":        false,
		"get":         false,
		"set-traffic": false,
		"disable":     false,
		"enable":      false,
	}

	for _, c := range cmd.Commands() {
		if _, exists := subcommands[c.Name()]; exists {
			subcommands[c.Name()] = true
		}
	}

	for cmd, found := range subcommands {
		if !found {
			t.Errorf("Subcommand '%s' not found", cmd)
		}
	}
}

func TestRootCmdHelp(t *testing.T) {
	cmd := NewRootCmd()
	output, err := executeCommand(cmd, "--help")

	if err != nil {
		t.Fatalf("Failed to execute help: %v", err)
	}

	if output == "" {
		t.Fatal("Help output is empty")
	}
}

func TestCreateCmd(t *testing.T) {
	cmd := NewCreateCmd()
	if cmd == nil {
		t.Fatal("NewCreateCmd returned nil")
	}
	if cmd.Use != "create <branch>" {
		t.Errorf("Expected Use='create <branch>', got '%s'", cmd.Use)
	}
}

func TestListCmd(t *testing.T) {
	cmd := NewListCmd()
	if cmd == nil {
		t.Fatal("NewListCmd returned nil")
	}
	if cmd.Use != "list" {
		t.Errorf("Expected Use='list', got '%s'", cmd.Use)
	}
}

func TestGetCmd(t *testing.T) {
	cmd := NewGetCmd()
	if cmd == nil {
		t.Fatal("NewGetCmd returned nil")
	}
	if cmd.Use != "get <name>" {
		t.Errorf("Expected Use='get <name>', got '%s'", cmd.Use)
	}
}

func TestSetTrafficCmd(t *testing.T) {
	cmd := NewSetTrafficCmd()
	if cmd == nil {
		t.Fatal("NewSetTrafficCmd returned nil")
	}
	if cmd.Use != "set-traffic <name>" {
		t.Errorf("Expected Use='set-traffic <name>', got '%s'", cmd.Use)
	}
}

func TestDisableCmd(t *testing.T) {
	cmd := NewDisableCmd()
	if cmd == nil {
		t.Fatal("NewDisableCmd returned nil")
	}
	if cmd.Use != "disable <name>" {
		t.Errorf("Expected Use='disable <name>', got '%s'", cmd.Use)
	}
}

// Helper function to execute commands
func executeCommand(cmd *cobra.Command, args ...string) (string, error) {
	cmd.SetArgs(args)
	output := ""
	cmd.SetOut(&testWriter{output: &output})
	return output, cmd.Execute()
}

type testWriter struct {
	output *string
}

func (w *testWriter) Write(p []byte) (n int, err error) {
	*w.output += string(p)
	return len(p), nil
}
