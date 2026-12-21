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

// ExpSyncedModeYAML returns a plain Kubernetes Deployment for synced-mode testing
func ExpSyncedModeYAML(name, branch string) string {
	return fmt.Sprintf(`
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-%s
  namespace: default
  labels:
    app.kubernetes.io/managed-by: gitops
    experiment: "true"
spec:
  replicas: 1
  selector:
    matchLabels:
      experiment-name: %s
  template:
    metadata:
      labels:
        experiment-name: %s
        experiment: "true"
    spec:
      containers:
      - name: test-app
        image: busybox:latest
        command: ["sleep", "3600"]
`, name, name, name)
}

// ExpDynamicModeYAML returns an Experiment CR YAML for dynamic-mode testing
func ExpDynamicModeYAML(name, branch string) string {
	return fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-%s
  namespace: default
  labels:
    app.kubernetes.io/managed-by: expo
spec:
  branch: %s
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: "24h"
`, name, branch)
}

// ExpDynamicModeWithTrafficYAML returns a dynamic experiment CR with traffic splitting
func ExpDynamicModeWithTrafficYAML(name, branch string, trafficPercent int) string {
	return fmt.Sprintf(`
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-%s
  namespace: default
  labels:
    app.kubernetes.io/managed-by: expo
spec:
  branch: %s
  workloadType: Deployment
  replicas: 1
  traffic: split
  trafficPercent: %d
  host: api.example.com
  ttl: "24h"
`, name, branch, trafficPercent)
}

// ExpBothModesYAML returns Kubernetes resources for both synced and dynamic modes
func ExpBothModesYAML(name, branch string) string {
	return fmt.Sprintf(`
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-%s-syn
  namespace: default
  labels:
    app.kubernetes.io/managed-by: gitops
    experiment: "true"
spec:
  replicas: 1
  selector:
    matchLabels:
      experiment-name: %s-syn
  template:
    metadata:
      labels:
        experiment-name: %s-syn
        experiment: "true"
    spec:
      containers:
      - name: test-app
        image: busybox:latest
        command: ["sleep", "3600"]
---
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-%s-dyn
  namespace: default
  labels:
    app.kubernetes.io/managed-by: expo
spec:
  branch: %s
  workloadType: Deployment
  replicas: 1
  traffic: none
`, name, name, name, name, branch)
}
