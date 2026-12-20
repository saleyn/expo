# Expo - Kubernetes Experiment Controller

**Expo** is a Kubernetes controller that enables teams to safely test risky feature branches in production by running experimental code alongside production workloads with controlled traffic exposure.

Inspired by the [article](https://github.com/saleyn/saleyn.github.io/blob/main/_posts/2026-12-19-experimentation-pods.md) "How to Test Risky Feature Branches in Production Without Breaking Everything," Expo makes the experimentation-pod pattern a native Kubernetes capability.

## Features

✅ **Native Kubernetes Integration** - CRD-based declarative API with full controller reconciliation  
✅ **Flexible Workloads** - Support for Deployments and StatefulSets  
✅ **Traffic Control** - Three modes: none (isolated), split (manual canary), all (production pool)  
✅ **Configuration** - Per-experiment ConfigMaps with production merging  
✅ **Auto-Cleanup** - TTL-based expiration and git webhook integration  
✅ **Observability** - Real-time status, pod readiness, and traffic metrics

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
- **[Design Document](openspec/changes/add-experiment-controller-core/design.md)** - Architecture and decisions
- **[Specifications](openspec/changes/add-experiment-controller-core/specs/)** - Detailed requirements

## Project Status

**Current:** 16/67 tasks complete (24%)

**Completed:**
- ✅ Full CRD implementation with all spec fields
- ✅ Core reconciliation loop with status management
- ✅ Deployment/StatefulSet reconciliation
- ✅ ConfigMap management with volume mounting
- ✅ Traffic mode framework
- ✅ Comprehensive API documentation
- ✅ Validation unit tests

**In Progress:**
- 🔄 Traffic modes (split with Ingress, all with Service)
- 🔄 TTL auto-expiration and cleanup
- 🔄 Git webhook integration

**Upcoming:**
- 📋 Testing suite (integration, end-to-end)
- 📋 RBAC manifest generation
- 📋 CLI tool (`exp` command)
- 📋 Example repository structure
- 📋 Deployment manifests and HA setup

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

Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

