# Expo Controller Testing Guide

This directory contains test suites for the Expo Kubernetes controller, with support for both unit tests and integration tests using k3d and podman.

## Prerequisites

- **Go**: 1.26.0+
- **kubectl**: 1.20+
- **k3d**: Latest version
- **podman**: Latest version (instead of docker)
- **Ginkgo**: v2.27+ (included in go.mod)

## Quick Start

### 1. Set Up k3d Test Cluster

The test cluster uses podman as the container runtime:

```bash
# Create a test cluster named "expo-test"
./test/k3d-setup.sh expo-test

# Verify cluster is running
kubectl get nodes -o wide
```

This creates:
- 1 control plane server
- 2 agent nodes
- Local registry at `localhost:5000`
- Load balancer on ports 8080/8443

### 2. Install Controller to Cluster

```bash
# Build controller image (uses podman)
make docker-build IMG=localhost:5000/expo:latest

# Push to local registry
make docker-push IMG=localhost:5000/expo:latest

# Deploy controller
make deploy IMG=localhost:5000/expo:latest
```

### 3. Run Tests

```bash
# Run all tests (unit + integration)
make test

# Run only unit tests
make test-unit

# Run only integration tests (requires running cluster)
make test-integration

# Run with verbose output
make test-verbose
```

## Test Structure

### Unit Tests (`api/v1/experiment_types_test.go`)
- CRD struct validation
- Field parsing and defaults
- Type system verification

**Run:** `make test-unit`

### Integration Tests (`test/e2e/integration_test.go`)
- Full reconciliation loop
- Deployment/StatefulSet creation
- ConfigMap management
- Status updates
- Resource cleanup
- Traffic mode handling

**Run:** `make test-integration`

**Requires:** Running k3d cluster with controller deployed

### End-to-End Tests (`test/e2e/e2e_test.go`)
- Complete workflows
- Multiple experiments
- Concurrent operations
- Error scenarios

**Run:** `make test-e2e`

## Test Cases

### Deployment Creation
```
✓ Should create Deployment with correct replicas
✓ Should set experiment labels
✓ Should derive image from branch name
```

### StatefulSet Creation
```
✓ Should create StatefulSet with correct replicas
✓ Should set ordinal pod naming
✓ Should create headless service
```

### ConfigMap Management
```
✓ Should create ConfigMap from spec.config
✓ Should mount ConfigMap to pods
✓ Should update ConfigMap on reconcile
```

### Status Updates
```
✓ Should transition through phases (Pending → Running)
✓ Should report pod readiness
✓ Should track traffic serving percentage
```

### Cleanup
```
✓ Should delete resources when disabled
✓ Should delete resources when deleted
✓ Should handle deletion cascades
```

### Traffic Modes
```
✓ Should set TrafficServing for none mode (0%)
✓ Should set TrafficServing for split mode (trafficPercent%)
✓ Should set TrafficServing for all mode (50%)
```

## Cluster Management

### View Cluster Status
```bash
# Get cluster info
k3d cluster list
k3d cluster info expo-test

# Access kubeconfig
k3d kubeconfig merge expo-test

# View nodes
kubectl get nodes -o wide

# View controller logs
kubectl logs -f deployment/expo-controller-manager -n expo-system
```

### Delete Cluster
```bash
k3d cluster delete expo-test
```

### Stop/Start Cluster
```bash
# Stop (pause) the cluster
k3d cluster stop expo-test

# Start (resume) the cluster
k3d cluster start expo-test
```

## Using Podman Instead of Docker

This project uses **podman** for all container operations:

```bash
# Build image with podman
podman build -t localhost:5000/expo:latest .

# Push to local registry
podman push localhost:5000/expo:latest

# Run container
podman run -it localhost:5000/expo:latest

# View images
podman images

# View running containers
podman ps
```

For Makefile targets, podman is configured as the default:
```bash
# In Makefile, CONTAINER_RUNTIME is set to podman
make docker-build      # Uses podman
make docker-push       # Uses podman
make docker-run        # Uses podman
```

## Debugging Tests

### View Controller Logs
```bash
kubectl logs -f deployment/expo-controller-manager -n expo-system
```

### Inspect Experiment Resources
```bash
# List all experiments
kubectl get experiments -A

# Describe an experiment
kubectl describe experiment <name>

# View experiment YAML
kubectl get experiment <name> -o yaml
```

### View Created Resources
```bash
# List deployments
kubectl get deployments

# List statefulsets
kubectl get statefulsets

# List configmaps
kubectl get configmaps

# View pod events
kubectl describe pod <pod-name>
```

### Run Test with Output
```bash
# Verbose test output with pod creation details
make test-verbose
```

## Continuous Integration

Tests are configured to run in CI/CD pipelines:

```bash
# Install dependencies
go mod download

# Run all tests
make test

# Check test coverage
make test-coverage
```

## Troubleshooting

### Cluster Won't Start
```bash
# Check podman is running
podman --version

# Check for port conflicts
netstat -ln | grep 8080
netstat -ln | grep 8443

# Clean up stale resources
podman system prune -a
k3d cluster delete expo-test
```

### Tests Fail to Connect to Cluster
```bash
# Verify cluster is running
kubectl get nodes

# Check kubeconfig
kubectl config current-context

# Switch to test cluster context
kubectl config use-context k3d-expo-test
```

### Image Push Fails
```bash
# Verify registry is running
podman ps | grep registry

# Check registry logs
podman logs expo-registry

# Restart registry
podman restart expo-registry
```

### Controller Not Reconciling
```bash
# Check controller is deployed
kubectl get deployment -n expo-system

# View controller logs
kubectl logs -f deployment/expo-controller-manager -n expo-system

# Check RBAC permissions
kubectl get clusterrole -l app.kubernetes.io/name=expo
```

## Performance Tips

1. **Run tests in parallel** (default):
   ```bash
   make test -j4
   ```

2. **Keep cluster running** between test runs to avoid startup overhead

3. **Use `-p` flag with ginkgo** to parallelize test execution:
   ```bash
   go run github.com/onsi/ginkgo/v2/ginkgo -p -r ./test/e2e
   ```

4. **Cache test images**:
   ```bash
   podman save localhost:5000/expo:latest -o /tmp/expo-image.tar
   podman load -i /tmp/expo-image.tar  # Load later
   ```

## Resources

- [k3d Documentation](https://k3d.io/)
- [Podman Documentation](https://podman.io/)
- [Ginkgo Testing Framework](https://onsi.github.io/ginkgo/)
- [Kubernetes Testing Best Practices](https://kubernetes.io/docs/tasks/debug-application-cluster/)
