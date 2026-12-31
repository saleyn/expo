# Helm Values Schema for Dual-Mode Experiments

This document describes the Helm values schema for declaring experiments that can be managed by either ArgoCD (synced mode) or Expo (dynamic mode).

## Overview

This page covers the values file for the Helm chart. The complete key list for
both the values file and `expo apply` is in the [Experiment File Reference](experiment-file.md).

Teams declare experiments in a Helm values file, typically `experiments/*.yaml`, as described in the [article](https://aleynikov.org/2026/12/19/experimentation-pods/). Each experiment may set a `mode` field that determines how Helm renders it. When it is unset, the mode comes from `globals.mode`, and then from the default, `dynamic`:

- **`mode: synced`** → renders as plain Kubernetes objects (Deployment, Service, Ingress) for ArgoCD to sync declaratively
- **`mode: dynamic`** → renders as an `Experiment` CR for Expo to reconcile with live traffic dial and TTL

## Globals

The shared `config/globals.yaml` file sets defaults for all experiments. Its
values use the same `globals:` block as an experiment file. A `globals` block in
an experiment file overrides these values for that file, and an entry's own
keys override both:

```yaml
# config/globals.yaml
globals:
  registry: ghcr.io/my-org/my-app   # chart only
  defaultReplicas: 1                # chart only
  containerPort: 8080               # chart only
  ingressClassName: nginx           # chart only; synced split entries
  traffic: none
  trafficPercent: 10
  workloadType: Deployment
  mode: synced                      # Default mode for all experiments (can be overridden per-experiment)
  clusters:
    - staging-eu
    - staging-us
    - production
```

`expo apply` and `expo lint` find this file by walking up from each experiment
file, or take `--globals <path>`. Helm reads it with `-f config/globals.yaml`
before the experiment file. The chart-only keys are ignored by `expo apply`.

**Mode default selection:**
- If your cluster uses **a GitOps tool** (ArgoCD, Flux, Kargo, etc.), set `mode: synced` in globals (safest, declarative, Git is source of truth)
- If your cluster uses **Expo only** (no GitOps tool), set `mode: dynamic` in globals (live dial, TTL-based cleanup, imperative control)
- If unspecified, defaults to `dynamic`, the same default as `expo apply`

## Experiment Schema

### Required Fields

- **`branch`** (string): Git branch name or image tag identifier (e.g., `feature/checkout-v2`).

### Mode Field

- **`mode`** (enum: `synced`, `dynamic`, default: from globals or `dynamic`): Determines how this experiment is rendered and managed. Inherits the default from the `globals` block, or falls back to `dynamic` if not specified anywhere. Set to `synced` for GitOps-managed experiments (Git is source of truth, any GitOps tool works). Set to `dynamic` to enable live traffic dial and TTL-based auto-cleanup via Expo. Can be overridden per-experiment.

### Optional Fields

- **`name`** (string, default: derived from `branch`): Unique short name (e.g., `checkout-v2`), from which the resource names are made. See [Name Derivation](experiment-file.md#name-derivation)
- **`replicas`** (integer, default: from globals): Number of pod replicas
- **`workloadType`** (enum: `Deployment`, `StatefulSet`, default: from globals): Workload type to create
- **`traffic`** (enum: `none`, `split`, default: from globals): Traffic routing mode
- **`trafficPercent`** (integer, 0-100, default: from globals): Traffic percentage for split mode
- **`host`** (string, required if traffic=split): Hostname that split mode weights; the production Ingress or HTTPRoute serves it
- **`match`** (object, optional, split only): Header or cookie rule that pins requests to the experiment. See [Match Rules](experiment-file.md#match-rules)
- **`splitBy`** (enum: `request`, `user`, default: `request`): `user` makes `trafficPercent` a share of the users, who each stay on one side. `user` needs dynamic mode and the gateway backend. See [Keep users on one side of a split](howto-pin-users.md)
- **`router`** (enum: `external`, optional, dynamic mode only): A proxy that Expo does not configure divides the traffic of `host`. See [Let your own proxy divide the traffic](howto-external-router.md)
- **`selectByHeader`** (boolean, default: false, dynamic mode and the gateway backend only): Requests can choose the experiment by name. Set it on each experiment; `globals` cannot set it
- **`baselineSelector`** (object, optional): Labels of the production pods whose template the experiment copies
- **`experimentGroup`** (string, optional, dynamic mode and the gateway backend only): Experiments in one group share a membership tag across services. See [Tag Propagation](tag-propagation.md)
- **`config`** (object, optional): Key-value settings. Synced entries get them as environment variables, dynamic ones as files under `/etc/config`. See [Experiment Configuration](config-overrides.md)
- **`enabled`** (boolean, default: true): Whether the experiment is active
- **`ttl`** (string, optional, e.g., `"7d"`, `"48h"`): Time-to-live for the experiment (dynamic mode only)
- **`targetClusters`** (array of strings, optional): List of cluster names where the experiment runs. Dynamic entries only: the synced template does not render it, so choose clusters for synced entries in the GitOps tool
- **`image`** (string, optional): Container image URI. If omitted, the chart uses `globals.registry` with a tag made from the branch, where characters that a tag cannot hold, such as `/`, become `-` (see [Image](experiment-file.md#image)). The chart fails if neither `image` nor `globals.registry` is set

## Mode-Specific Behavior

### Synced Mode (`mode: synced`)

Experiments in synced mode are rendered as standard Kubernetes objects. Git is the source of truth. A GitOps tool (ArgoCD, Flux, Kargo, etc.) syncs them declaratively.

**Pod naming:** `experiment-syn-<name>` (e.g., `experiment-syn-checkout-v2`)

**Rendered resources:**
- `Deployment` or `StatefulSet` (based on workloadType)
- `Service`, and a headless `Service` for a `StatefulSet`
- `Ingress` (if traffic=split)

There is no `ConfigMap`: `config` becomes environment variables of the container.

**Ownership labels:** `app.kubernetes.io/managed-by: gitops` (or GitOps-tool-specific labels)

**Mode-specific notes:**
- `ttl` field is **not rendered** (Git owns expiry via deletion)
- `experimentGroup` is **not rendered** (no controller routes on the group; `expo lint` warns)
- `splitBy: user`, `selectByHeader` and `router: external` **fail the render** (they need the controller)
- Traffic dial is **static** (requires Git commit to change)
- Cleanup is **manual** (delete the experiment spec from Git)
- Works with any GitOps tool (ArgoCD, Flux, Kargo, etc.)

### Dynamic Mode (`mode: dynamic`)

Experiments in dynamic mode are rendered as `Experiment` CRs. Expo owns the lifecycle.

**Pod naming:** `experiment-dyn-<name>` (e.g., `experiment-dyn-checkout-v2`)

**Rendered resource:** Single `Experiment` CR with all spec fields

**Ownership labels:** `app.kubernetes.io/managed-by: expo`

**Mode-specific features:**
- `ttl` field **is active** (Expo auto-disables after the duration)
- Traffic dial is **live** (use `kubectl patch` or `expo set-traffic` to change)
- Cleanup is **automatic** (TTL expires or manual disable via `kubectl patch`)

## Examples

### Synced Mode: GitOps-managed Canary

```yaml
# experiments/checkout-v2-synced.yaml
experiments:
  - name: checkout-v2
    branch: feature/checkout-v2
    mode: synced              # ArgoCD owns this
    replicas: 2
    traffic: split
    trafficPercent: 10        # Note: static in synced mode
    host: api.example.com
    enabled: true
```

Helm renders a `Deployment`, `Service`, and canary `Ingress`. ArgoCD syncs it. To adjust traffic or disable, edit the YAML and commit.

### Dynamic Mode: Live-dialed Experiment

```yaml
# experiments/payment-retry-dynamic.yaml
experiments:
  - name: payment-retry
    branch: feature/payment-retry
    mode: dynamic             # Expo owns this
    replicas: 2
    traffic: split
    trafficPercent: 10        # Note: live-adjustable in dynamic mode
    host: api-dyn.example.com
    ttl: "7d"                 # Auto-disable after 7 days
    config:
      FEATURE_FLAG: "true"
      LOG_LEVEL: "debug"
```

Helm renders an `Experiment` CR. Expo reconciles it. To adjust traffic, run:
```bash
kubectl patch experiment experiment-dyn-payment-retry --type merge -p '{"spec":{"trafficPercent":15}}'
```

### Both Modes for the Same Branch

Teams can declare the same branch in both modes to compare:

```yaml
# experiments/auth-upgrade.yaml
experiments:
  - name: auth-upgrade-argocd
    branch: feature/auth-upgrade
    mode: synced
    replicas: 1
    traffic: none
    enabled: true

  - name: auth-upgrade-expo
    branch: feature/auth-upgrade
    mode: dynamic
    replicas: 1
    traffic: none
    ttl: "24h"
```

This creates:
- `experiment-syn-auth-upgrade-argocd` (ArgoCD-managed Deployment)
- `experiment-dyn-auth-upgrade-expo` (Expo-managed Experiment CR)

Both can run simultaneously without collision.

## Validation

When using `expo lint` or `expo create --dry-run`, mode-aware validation applies:

**Synced mode warnings:**
- If `ttl` is set: warning that TTL is ignored (Git owns expiry)
- If `trafficPercent` is non-default: warning that traffic is static (requires Git edits)
- If `experimentGroup` is set: warning that it is ignored, because tag
  propagation needs the controller

**Synced mode errors:**
- If `splitBy: user`, `selectByHeader: true` or `router: external` is set: they need the controller

**Dynamic mode:**
- Validates that `ttl` format is correct (e.g., `7d`, `48h`)
- Validates that `trafficPercent` is 0-100

## Helm Templating

The `charts/expo-experiments` chart forks on the `mode` field, in this shape. Use
the chart rather than writing this template; see
[Helm Templating for Dual-Mode Experiments](helm-templating-dual-mode.md).

```yaml
{{- range .Values.experiments }}
{{- if eq .mode "synced" }}
# Render plain Deployment / Service / Ingress
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-{{ .name }}
  ...
{{- else if eq .mode "dynamic" }}
# Render Experiment CR
---
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-{{ .name }}
  ...
{{- end }}
{{- end }}
```

See [`charts/expo-experiments/templates`](https://github.com/saleyn/expo/tree/main/charts/expo-experiments/templates) for the complete templates.

## Validation

### JSON Schema (for values.schema.json)

Teams can add JSON schema validation to their Helm chart to validate the mode field early:

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "experiments": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "name": {
            "type": "string",
            "minLength": 1,
            "pattern": "^[a-z0-9-]+$"
          },
          "branch": {
            "type": "string",
            "minLength": 1
          },
          "mode": {
            "type": "string",
            "enum": ["synced", "dynamic"],
            "default": "dynamic"
          },
          "replicas": {
            "type": "integer",
            "minimum": 0
          },
          "workloadType": {
            "type": "string",
            "enum": ["Deployment", "StatefulSet"]
          },
          "traffic": {
            "type": "string",
            "enum": ["none", "split"]
          },
          "trafficPercent": {
            "type": "integer",
            "minimum": 0,
            "maximum": 100
          },
          "ttl": {
            "type": "string",
            "pattern": "^([0-9]+(\\.[0-9]+)?d|([0-9]+(\\.[0-9]+)?(h|ms|m|s|us|µs|ns))+)$"
          },
          "splitBy": {
            "type": "string",
            "enum": ["request", "user"]
          },
          "router": {
            "type": "string",
            "enum": ["external"]
          },
          "selectByHeader": {
            "type": "boolean"
          },
          "experimentGroup": {
            "type": "string",
            "minLength": 1,
            "maxLength": 63,
            "pattern": "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"
          }
        },
        "required": ["branch"]
      }
    }
  }
}
```

### Helm Chart Validation (Chart.yaml)

Add validation metadata to `Chart.yaml`:

```yaml
apiVersion: v2
name: experiments
version: 1.0.0

# Enable values schema validation
kubeVersion: ">=1.20"

# Optional: add a maintenance note
home: https://github.com/saleyn/expo
sources:
  - https://github.com/saleyn/expo
```

### CLI Validation (expo lint)

The `expo lint` command validates the mode field and warns about mode-incompatible settings:

```console
$ expo lint experiments/checkout-v2.yaml      # valid synced entry
✓ experiments/checkout-v2.yaml (1 experiment(s)) - OK

✓ Validation passed - 1 experiment(s) are valid

$ expo lint experiments/payment.yaml          # synced entry with ttl: warning, exit 0
✓ experiments/payment.yaml (1 experiment(s)) - OK
    warning: experiment-syn-payment-retry: spec.ttl is ignored in synced mode (Git owns expiry, not Expo)

✓ Validation passed - 1 experiment(s) are valid

$ expo lint experiments/broken.yaml           # invalid mode: error, exit 1
✗ experiments/broken.yaml
    experiment-dyn-broken: spec.mode must be synced or dynamic, got "invalid"
Error: lint failed: 1 issue(s) in 1 experiment(s)
```

See [CLI Reference](cli.md) for details on `expo lint` and `expo create --dry-run`.
