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

- **[API Reference](docs/api.md)** - Complete CRD specification with examples
- **[CLI Reference](docs/cli.md)** - Command-line tool usage and examples
- **[Example Experiments](examples/experiments/README.md)** - YAML examples and patterns
- **[Testing Guide](test/README.md)** - How to run tests with k3d and podman
- **[Design Document](openspec/changes/add-experiment-controller-core/design.md)** - Architecture and decisions
- **[Specifications](openspec/changes/add-experiment-controller-core/specs/)** - Detailed requirements

## Project Status

**Current:** 32/75 tasks complete (43%)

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
- ✅ Comprehensive API documentation
- ✅ Example YAML files and patterns
- ✅ CLI tool (`exp` command) with 5 subcommands
- ✅ Testing infrastructure (unit, integration, e2e)
- ✅ GitHub Actions CI/CD workflow with k3d + podman
- ✅ Error reporting and status messages

**In Progress:**
- 🔄 Git webhook integration (branch events, auto-disable)
- 🔄 Deployment manifests and HA setup
- 🔄 Additional documentation (best practices, troubleshooting)

**Upcoming:**
- 📋 Webhook server implementation
- 📋 Example repository structure
- 📋 More integration tests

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