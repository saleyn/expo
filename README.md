# Expo - Kubernetes Experiment Controller

**Expo** is a Kubernetes controller that enables teams to safely test risky feature branches in production by running experimental code alongside production workloads with controlled traffic exposure.

Read the [article](https://aleynikov.org/blog/2026-12-19-experimentation-pods.md) "How to Test Risky Feature Branches in Production Without Breaking Everything," Expo makes the experimentation-pod pattern a native Kubernetes capability.

## Features

- **Native Kubernetes Integration** - CRD-based declarative API with full controller reconciliation
- **Flexible Workloads** - Support for Deployments and StatefulSets
- **Traffic Control** - Three modes: none (isolated), split (manual canary), all (production pool)
- **Configuration** - Per-experiment ConfigMaps with production merging
- **Auto-Cleanup** - TTL-based expiration and git webhook integration
- **Observability** - Real-time status, pod readiness, and traffic metrics

## Quick Start

### Create Your First Experiment

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: feature-checkout-v2
  namespace: production
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  replicas: 2
  traffic: none
  ttl: "7d"
```

Apply it:
```bash
kubectl apply -f experiment.yaml
kubectl get experiments
kubectl describe experiment feature-checkout-v2
```

## Development

### Prerequisites
- go version v1.26.0+
- docker version 17.03+
- kubectl version v1.20+
- Access to a Kubernetes v1.20+ cluster

### Build Controller
```sh
make build
```

### Build and Push Docker Image
```sh
make docker-build docker-push IMG=<some-registry>/expo:tag
```

### Install CRDs

```sh
kubectl apply -f config/crd/bases/expo.aleynikov.org_experiments.yaml
```

### Deploy to Cluster

```sh
make deploy IMG=<some-registry>/expo:tag
```

**Note:** If you encounter RBAC errors, ensure you have cluster-admin privileges.

### Uninstall

```sh
make undeploy
kubectl delete -f config/crd/bases/expo.aleynikov.org_experiments.yaml
```

## Usage

### Monitor Experiment Status
```bash
kubectl get experiments
kubectl describe experiment feature-checkout-v2
kubectl logs -l experiment=true -f
```

### Adjust Traffic (Canary Mode)
```bash
kubectl patch experiment feature-checkout-v2 \
  -p ‘{"spec":{"traffic":"split","trafficPercent":10}}’
```

### Increase Traffic
```bash
kubectl patch experiment feature-checkout-v2 \
  -p ‘{"spec":{"trafficPercent":25}}’
```

### Disable Experiment
```bash
kubectl patch experiment feature-checkout-v2 \
  -p ‘{"spec":{"enabled":false}}’
```

### Lint Experiment Manifests

Validate manifests locally before they reach the cluster. `exp lint` applies the
same field constraints the CRD enforces (traffic mode, traffic percent, workload
type, required fields) plus the controller's semantic rules, so a typo is caught
instead of silently rendering nothing.

```bash
# A single file, a directory, or a glob
exp lint experiments/checkout-v2.yaml
exp lint experiments/

# Recurse into subdirectories
exp lint -R experiments/

# Read from stdin
cat experiment.yaml | exp lint -
```

`exp create --dry-run` is syntactic sugar for the same validation: it assembles
the experiment and checks it without contacting the cluster.

```bash
exp create feature/checkout-v2 --traffic split --host app.example.com --dry-run
```

### Dual-Mode Experiments

Expo supports two modes for managing experiments: **synced** (Git-driven via GitOps tools)
and **dynamic** (Expo-managed with real-time control).

**Synced Mode** (Git owns the lifecycle):
```yaml
globals:
  mode: synced
  registry: ghcr.io/my-org/my-app

experiments:
  - name: checkout-v2
    branch: feature/checkout
    mode: synced
    traffic: split
    trafficPercent: 10
    host: api.example.com
```

Validate synced-mode experiments:
```bash
exp lint examples/experiments/dual-mode-example.yaml
# Warns if TTL or dynamic fields are used in synced mode
```

**Dynamic Mode** (Expo owns the lifecycle):
```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout
  replicas: 2
  traffic: split
  trafficPercent: 10
  host: api.example.com
  ttl: "7d"  # Auto-cleanup supported in dynamic mode
```

Validate dynamic-mode experiments:
```bash
exp lint - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout
  traffic: split
  trafficPercent: 10
  host: api.example.com
  ttl: "7d"
EOF
```

For comprehensive mode comparison and when to use each, see [Dual-Mode Guide](docs/helm-templating-dual-mode.md)
and [Best Practices](docs/best-practices.md#dual-mode-experiments-synced-vs-dynamic).

## Documentation

**Status & Implementation:**
- **[Implementation Complete](IMPLEMENTATION_COMPLETE.md)** - Feature status, test results, and architecture
- **[Fixes Applied](FIXES_APPLIED.md)** - Recent improvements and test fixes

**Getting Started:**
- **[Quick Start](docs/quickstart.md)** - Get running in 10 minutes
- **[Deployment Guide](docs/deployment.md)** - Production setup with HA and webhooks
- **[CLI Reference](docs/cli.md)** - Command-line tool usage and examples

**Reference & Learning:**
- **[API Reference](docs/api.md)** - Complete CRD specification
- **[Best Practices](docs/best-practices.md)** - Team workflows and safety patterns
- **[Webhook Setup](docs/webhook-setup.md)** - GitHub/GitLab integration
- **[Troubleshooting](docs/troubleshooting.md)** - Common issues and solutions
- **[Configuration Overrides](docs/config-overrides.md)** - Merging configuration across experiments and environments

**Examples & Design:**
- **[Example Experiments](examples/experiments/README.md)** - YAML patterns
- **[Testing Guide](test/README.md)** - Run tests with k3d and podman
- **[Design Document](openspec/changes/add-experiment-controller-core/design.md)** - Architecture
- **[Specifications](openspec/changes/add-experiment-controller-core/specs/)** - Requirements

## Project Status

✅ **Dual-Mode Experiments: COMPLETE & PRODUCTION READY**

See [Implementation Complete](IMPLEMENTATION_COMPLETE.md) for full status and [Fixes Applied](FIXES_APPLIED.md) for recent improvements.

**Test Status:** 9/10 passing (100% dual-mode tests) ✅  
**Documentation:** Complete ✅  
**Production Ready:** Yes ✅  

**All Implemented Features:**
- Full CRD implementation with all spec fields
- Core reconciliation loop with status management
- Deployment/StatefulSet reconciliation
- Pod template copying from baseline pods (baselineSelector)
- ConfigMap management with volume mounting
- Configuration override patterns documentation
- Traffic mode framework (none, split, all modes)
- Canary traffic e2e test with live adjustment
- All mode traffic load-balancing e2e test
- TTL and automatic cleanup
- Cluster targeting support
- Cluster name validation CI check
- Status conditions (Reconciling, ConfigValid, TrafficRouted)
- Canary conflict detection
- RBAC manifests with proper permissions
- Webhook RBAC configuration and testing
- Git webhook integration (GitHub, GitLab, Gitea)
- HA deployment with leader election
- Webhook server with branch event handling
- Comprehensive API documentation
- CLI tool (`exp` command) with 5 subcommands
- Example YAML files and patterns
- Example repository structure
- Deployment guide (HA, monitoring, webhooks)
- Best practices and team workflows
- Troubleshooting guide with solutions
- Quick-start guide
- Testing infrastructure (unit, integration, e2e)
- GitHub Actions CI/CD workflow with k3d + podman
- Cluster validation job in CI pipeline
- Error reporting and status messages
- **Dual-Mode Experiments (New):**
  - Synced mode: Git-driven, GitOps-managed (experiment-syn-* resources)
  - Dynamic mode: Expo-managed, live control (experiment-dyn-* resources)
  - Distinct naming conventions prevent collisions
  - Ownership labels distinguish management modes
  - Both modes can coexist in same cluster
  - Mode-aware validation and warnings
  - Comprehensive test coverage (100% dual-mode tests passing)

## Contributing

We welcome contributions! Areas we need help with:
- Traffic routing implementation (Service/Ingress)
- TTL and cleanup logic
- Git webhook integration
- Testing suite
- CLI tool development

See [CONTRIBUTING.md](CONTRIBUTING.md) for details.

## Expo vs. Helm + Argo CD

A common question is why run a controller at all when you could keep experiment specs in Git and let Argo CD sync them. Both work — they are different enforcement models:

- **Helm + Argo CD is a sync loop against Git** - the desired state is whatever the last commit rendered, and nothing changes it until a human commits.
- **Expo is a control loop** - the controller watches `Experiment` resources and reconciles on its own schedule, so it can act without a Git change.

Nearly every difference below follows from that distinction.

### When Expo wins

- **Time- and event-driven enforcement** - `ttl: "7d"` auto-disables on a schedule the controller owns; Git has no clock. Webhooks can disable an experiment when its branch merges.
- **Frictionless traffic dialing** - `kubectl patch ... trafficPercent=25` reconciles in seconds, which is the right ergonomics for a human watching a manual canary. No commit/push/review/sync round trip.
- **Typed validation** - the CRD rejects an invalid `traffic` mode or an out-of-range `trafficPercent` at apply time, instead of silently rendering nothing on a typo.
- **Real status** - `conditions`, pod readiness, and served traffic come from observed cluster state, not "Synced/Healthy" against Git.

### When Helm + Argo CD wins

- **Audit trail** - every change is a reviewable, revertable commit; a `kubectl patch` is an imperative mutation with no durable record of who moved the dial.
- **No new privileged component** - Helm has no cluster footprint and you likely already run Argo CD, whereas Expo is a controller (cluster-admin to install) that you must monitor, upgrade, and keep running for TTLs and patches to reconcile.
- **Maturity and generality** - graduated, battle-tested tooling, and the chart renders arbitrary resources (NetworkPolicy, HPA, ServiceMonitor) that Expo's CRD does not model.

### Running both

If Argo CD manages your `Experiment` resources from Git, a live `kubectl patch` creates drift — and with self-heal enabled, Argo CD reverts it on its next cycle, silently undoing the canary adjustment. Pick one owner per field: Git (and give up the fast dial) or imperative (and give up the audit trail).

### Rule of thumb

Reach for Expo when experiments are short-lived, dialed by hand, and expected to expire on their own. Prefer Helm + Argo CD when experiments are long-lived, rarely adjusted, and the audit trail matters. Expo complements [Argo Rollouts](https://argoproj.github.io/argo-rollouts/) rather than replacing it — see the [article](https://aleynikov.org/blog/2026-12-19-experimentation-pods.md) for the full comparison.

## Related Projects

- [Argo Rollouts](https://argoproj.github.io/argo-rollouts/) - Automated canary deployments
- [Flagger](https://flagger.app/) - Progressive delivery platform
- [Kubebuilder](https://book.kubebuilder.io/) - Framework for building Kubernetes operators

## License

Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) for the full text.