# Expo - Kubernetes Experiment Controller

**Expo** is a Kubernetes controller that enables teams to safely test risky feature branches in production by running experimental code alongside production workloads with controlled traffic exposure.

Inspired by the [article](https://github.com/saleyn/saleyn.github.io/blob/main/_posts/2026-12-19-experimentation-pods.md) "How to Test Risky Feature Branches in Production Without Breaking Everything," Expo makes the experimentation-pod pattern a native Kubernetes capability.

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
apiVersion: expo.k8s.io/v1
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
kubectl apply -f config/crd/bases/expo.k8s.io_experiments.yaml
```

### Deploy to Cluster

```sh
make deploy IMG=<some-registry>/expo:tag
```

**Note:** If you encounter RBAC errors, ensure you have cluster-admin privileges.

### Uninstall

```sh
make undeploy
kubectl delete -f config/crd/bases/expo.k8s.io_experiments.yaml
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

## Documentation

**Getting Started:**
- **[Quick Start](docs/quickstart.md)** - Get running in 10 minutes
- **[Deployment Guide](docs/deployment.md)** - Production setup with HA and webhooks
- **[CLI Reference](docs/cli.md)** - Command-line tool usage and examples

**Reference & Learning:**
- **[API Reference](docs/api.md)** - Complete CRD specification
- **[Best Practices](docs/best-practices.md)** - Team workflows and safety patterns
- **[Webhook Setup](docs/webhook-setup.md)** - GitHub/GitLab integration
- **[Troubleshooting](docs/troubleshooting.md)** - Common issues and solutions

**Examples & Design:**
- **[Example Experiments](examples/experiments/README.md)** - YAML patterns
- **[Testing Guide](test/README.md)** - Run tests with k3d and podman
- **[Design Document](openspec/changes/add-experiment-controller-core/design.md)** - Architecture
- **[Specifications](openspec/changes/add-experiment-controller-core/specs/)** - Requirements

## Project Status

**Current:** 40/75 tasks complete (53%)

**Completed:**
- ✅ Full CRD implementation with all spec fields
- ✅ Core reconciliation loop with status management
- ✅ Deployment/StatefulSet reconciliation
- ✅ ConfigMap management with volume mounting
- ✅ Traffic mode framework (none, split, all modes)
- ✅ TTL and automatic cleanup
- ✅ Cluster targeting support
- ✅ Status conditions (Reconciling, ConfigValid, TrafficRouted)
- ✅ Canary conflict detection
- ✅ RBAC manifests with proper permissions
- ✅ Git webhook integration (GitHub, GitLab, Gitea)
- ✅ HA deployment with leader election
- ✅ Webhook server with branch event handling
- ✅ Comprehensive API documentation
- ✅ CLI tool (`exp` command) with 5 subcommands
- ✅ Example YAML files and patterns
- ✅ Deployment guide (HA, monitoring, webhooks)
- ✅ Best practices and team workflows
- ✅ Troubleshooting guide with solutions
- ✅ Quick-start guide
- ✅ Testing infrastructure (unit, integration, e2e)
- ✅ GitHub Actions CI/CD workflow with k3d + podman
- ✅ Error reporting and status messages

**In Progress:**
- 🔄 Webhook integration tests (10.7)
- 🔄 Integration and validation workflows (16.1-16.4)
- 🔄 Example repository structure (14.7-14.8)

**Remaining:**
- 📋 Pod template copying from baseline (3.4)
- 📋 Config override documentation (4.3)
- 📋 Canary traffic tests (6.4, 7.2)
- 📋 Cluster validation checks (9.2)
- 📋 Webhook RBAC and testing (13.2-13.3)
- 📋 Integration and validation (16.1-16.4)
- 📋 Example repo structure (14.7-14.8)

## Contributing

We welcome contributions! Areas we need help with:
- Traffic routing implementation (Service/Ingress)
- TTL and cleanup logic
- Git webhook integration
- Testing suite
- CLI tool development

See [CONTRIBUTING.md](CONTRIBUTING.md) for details.

## Related Projects

- [Argo Rollouts](https://argoproj.github.io/argo-rollouts/) - Automated canary deployments
- [Flagger](https://flagger.app/) - Progressive delivery platform
- [Kubebuilder](https://book.kubebuilder.io/) - Framework for building Kubernetes operators

## License

Copyright 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) for the full text.