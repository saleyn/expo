# Expo Controller Testing Guide

This directory contains test suites for the Expo Kubernetes controller, with support for both unit tests and integration tests using k3d and podman.

## Prerequisites

- **Go**: 1.26.0+
- **kubectl**: 1.20+
- **k3d**: Latest version
- **podman**: Latest version (instead of docker)
- **Ginkgo**: v2.27+ (included in go.mod)

## Quick Start

### Option 1: Automated k3d Tests (Recommended)

```bash
# Run all tests with automatic setup and cleanup
make test-k3d

# Run only the gateway backend specs, or only the shared-host spec
make test-k3d-gateway
make test-k3d-shared-host

# Or keep the cluster running for debugging
make test-k3d-keep

# View logs if keeping cluster
make k3d-logs
```

### Option 2: Manual k3d Setup

k3d runs on rootful podman, so the podman API service and the k3d commands need `sudo`
(passwordless sudo is required). The cluster does not survive a run unless you ask it to.

```bash
# 1. Run the suite and keep the cluster afterwards for inspection
make test-k3d-keep

# 2. Use the kept cluster (the runner prints the kubeconfig path)
KUBECONFIG=<path printed by the runner> kubectl get pods -A

# 3. Delete the cluster and stop the podman API service when done
make k3d-cleanup
```

### Unit Tests (No Cluster Required)

```bash
# Generate code, format and vet, then run the unit and envtest tests
make test

# Run the same tests only
make test-unit

# Run only integration tests (requires running cluster)
make test-integration

# Run with verbose output
make test-verbose
```

## Test Structure

### Unit and envtest Tests (`api/`, `cmd/`, `internal/`, `test/integration`, `test/edgebuckets`)
- API types, validation and defaults
- Reconciler, traffic routers and webhooks, against the API server of envtest
- The CLI, chart rendering, and the Lua filter of `charts/expo-edge-buckets`

**Run:** `make test-unit`

### Integration Tests (`test/e2e/k3d_experiments_test.go`)
- Full reconciliation loop
- Deployment/StatefulSet creation
- ConfigMap management
- Status updates
- Resource cleanup
- Traffic mode handling

**Run:** `make test-integration`, or `make test-k3d` as part of the whole suite

**Requires:** Running k3d cluster with controller deployed

### End-to-End Tests 

#### e2e_test.go - Controller Deployment
- Controller manager pod startup
- Metrics endpoint availability
- Proper pod readiness

**Run:** `make test-e2e`

#### k3d_experiments_test.go - Feature Testing
Complete Experiment CRD functionality tests with real Kubernetes:
- Deployment/StatefulSet creation from Experiment
- Status management (phases, conditions)
- Traffic routing modes (none, split)
- ConfigMap management
- TTL and auto-cleanup
- Cluster targeting
- Error handling

**Run:** `make test-k3d`

## Running k3d Tests

The `make test-k3d` target provides a fully automated end-to-end test suite:

1. **Creates k3d cluster** with podman runtime, 1 control plane, 2 agents
2. **Builds controller** image and imports it into the cluster
3. **Deploys controller** with CRDs to the cluster
4. **Runs all tests** against the live controller
5. **Cleans up** cluster, images, and containers

### Usage

```bash
# Full test run with cleanup
make test-k3d

# Keep cluster running for debugging (rootful podman; sudo required)
make test-k3d-keep

# Cleanup of a kept cluster and its podman API service
make k3d-cleanup                  # Delete cluster
make k3d-logs                     # View logs
```

### Test Cases

##### Deployment Creation (k3d)
```
✓ Should create Deployment from Experiment with correct replicas
✓ Should set experiment labels correctly
✓ Should create StatefulSet when specified
✓ Should set StatefulSet ordinal naming
```

#### Status Management (k3d)
```
✓ Should transition Experiment phase to Running
✓ Should update TrafficServing status correctly
✓ Should report pod readiness
```

#### Traffic Modes (k3d)
```
✓ Should handle split mode (canary) with correct percentage
✓ Should create Ingress for canary traffic
✓ Should handle none mode (isolated)
```

#### Traffic Distribution (k3d, `test/e2e/traffic_test.go`)

These specs send real HTTP requests and count which pods answer. They install
ingress-nginx from the vendored manifest in `test/e2e/testdata/`, run a
production Deployment, Service and Ingress on `agnhost netexec` (whose
`/hostname` endpoint returns the pod name), and send 1000 requests per
measurement through a `kubectl port-forward` to the ingress controller.
```
✓ Split mode at 20% sends 15-25% of requests to the experiment
✓ A live patch to 50% moves the share to 43-57%
✓ Deleting the experiment returns all requests to production
```
The production Ingress has the annotation
`expo.aleynikov.org/max-traffic-percent: "50"`, since the default budget of a host
is 20%. The test clusters run without Traefik, so ingress-nginx is the only
IngressClass. The images come from registry.k8s.io, except the
`nginx:stable-alpine` of the shared-host splitter, which is from docker.io.

#### Shared Host (k3d, `test/e2e/shared_host_test.go`)

These specs put several split experiments on one host and measure 2000 requests
at a time. `make test-k3d` includes them; `make test-k3d-shared-host` runs only
them.
```
✓ Two experiments at 5% and 10% get about those shares through the splitter
✓ A third experiment over the budget is refused until the operator raises it
✓ No request fails while an experiment leaves, and the last one gets its own canary
```
To run other specs alone, set `E2E_FOCUS` to a regular expression of their names:
`E2E_FOCUS="..." make test-k3d`.

#### ConfigMap Management (k3d)
```
✓ Should create ConfigMap from spec.config
✓ Should mount ConfigMap to deployment
✓ Should preserve config data
```

#### Experiment Disabling (k3d)
```
✓ Should disable experiment when enabled: false
✓ Should delete deployment when disabled
✓ Should update status to Disabled
```

#### TTL and Auto-Cleanup (k3d)
```
✓ Should auto-disable when TTL expires
✓ Should clean up resources after TTL
✓ Should delete deployment on cleanup
```

#### Cluster Targeting (k3d)
```
✓ Should skip reconciliation when not targeted
✓ Should reconcile when cluster matches target
✓ Should validate cluster names
```

#### Error Handling (k3d)
```
✓ Should reject invalid workload types
✓ Should handle spec validation errors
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
podman build -t localhost/expo:k3d .

# Import it into a running k3d cluster
podman save -o /tmp/expo-image.tar localhost/expo:k3d
sudo env DOCKER_HOST=unix:///run/podman/podman.sock \
  k3d image import /tmp/expo-image.tar -c expo-test

# View images
podman images

# View running containers
podman ps
```

The Makefile uses podman when it is installed, and docker otherwise. Set
`CONTAINER_TOOL` to choose:
```bash
make docker-build                         # podman, when installed
make docker-build CONTAINER_TOOL=docker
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

# Run the unit and envtest tests; writes _build/coverage.out
make test-unit

# Show the coverage of each function
go tool cover -func=_build/coverage.out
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

### Pods Cannot Pull the Controller Image
The runner imports the image into the cluster; no registry is involved. List what a
node has:
```bash
sudo podman exec k3d-expo-test-server-0 crictl images | grep expo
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

1. **Keep the cluster running** between test runs to avoid startup overhead
   (`make test-k3d-keep`)

2. **Run only the specs you need** with `E2E_FOCUS`

## Resources

- [k3d Documentation](https://k3d.io/)
- [Podman Documentation](https://podman.io/)
- [Ginkgo Testing Framework](https://onsi.github.io/ginkgo/)
- [Kubernetes Testing Best Practices](https://kubernetes.io/docs/tasks/debug-application-cluster/)
