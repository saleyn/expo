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

package utils

import (
	"bytes"
	"fmt"
	"io"
)

// StringReader returns a reader over a string for use with exec.Cmd
func StringReader(s string) io.Reader {
	return bytes.NewReader([]byte(s))
}

// ExpSyncedModeYAML returns a Helm values file for a synced-mode experiment
func ExpSyncedModeYAML(name, branch string) string {
	return fmt.Sprintf(`
globals:
  mode: synced
  registry: ghcr.io/test/experiment
  containerPort: 8080

experiments:
  - name: %s
    branch: %s
    mode: synced
    replicas: 1
    enabled: true
`, name, branch)
}

// ExpDynamicModeYAML returns a Helm values file for a dynamic-mode experiment
func ExpDynamicModeYAML(name, branch string) string {
	return fmt.Sprintf(`
globals:
  mode: dynamic
  registry: ghcr.io/test/experiment
  containerPort: 8080

experiments:
  - name: %s
    branch: %s
    mode: dynamic
    replicas: 1
    ttl: "24h"
    enabled: true
`, name, branch)
}

// ExpDynamicModeWithTrafficYAML returns a dynamic experiment with traffic splitting
func ExpDynamicModeWithTrafficYAML(name, branch string, trafficPercent int) string {
	return fmt.Sprintf(`
globals:
  mode: dynamic
  registry: ghcr.io/test/experiment
  containerPort: 8080

experiments:
  - name: %s
    branch: %s
    mode: dynamic
    traffic: split
    trafficPercent: %d
    host: api.example.com
    replicas: 1
    ttl: "24h"
    enabled: true
`, name, branch, trafficPercent)
}

// ExpBothModesYAML returns experiment configs for both synced and dynamic modes
func ExpBothModesYAML(name, branch string) string {
	return fmt.Sprintf(`
globals:
  registry: ghcr.io/test/experiment
  containerPort: 8080

experiments:
  - name: %s-syn
    branch: %s
    mode: synced
    replicas: 1
    enabled: true

  - name: %s-dyn
    branch: %s
    mode: dynamic
    replicas: 1
    ttl: "24h"
    enabled: true
`, name, branch, name, branch)
}
