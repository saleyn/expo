# Proposal

## Why

Production traffic finds bugs that staging tests do not. The article "How to
Test Risky Feature Branches in Production Without Breaking Everything" describes
a battle-tested Helm-based pattern for running experimental code alongside
production via separate Deployments, with a manually-controlled traffic dial.
This pattern works, but it requires careful Helm templating, manual YAML
coordination, and discipline to avoid cleanup gotchas. Making this a first-class
Kubernetes capability—via a native CRD and controller—removes the operational
friction and lets teams focus on validation instead of infrastructure.

## What Changes

We introduce two new Kubernetes resources:

- **Experiment CRD**: A declarative way to define and manage experimental
  workloads. Each `Experiment` specifies a branch/image, replica count, target
  workload type (Deployment or StatefulSet), configuration overrides, and
  traffic mode. The CRD is the user-facing API.
- **Experiment Controller**: A reconciliation loop that watches `Experiment`
  resources and creates/updates/deletes the underlying Deployment or
  StatefulSet, ConfigMap, Service, and Ingress resources. The controller
  enforces gating conditions (single canary per host, clean cluster validation),
  handles cleanup via TTL, and prevents orphaned resources.

Both Deployments and StatefulSets are supported from day one. Traffic modes are
introduced in phases: `none` (default, no user traffic), `split` (manual canary
via weighted Ingress), and `all` (experiment pods join the production Service
pool).

## Capabilities

### New Capabilities

- `experiment-crd`: The `Experiment` custom resource definition. Covers the
  schema (branch, image, replicas, workload type, config, traffic mode, TTL,
  cluster targeting, enabled flag), validation, and CRD lifecycle.

- `experiment-controller-core`: The reconciliation controller that manages
  Experiment objects. Covers watching Experiments, deriving and rendering
  underlying Kubernetes resources (Deployment/StatefulSet, ConfigMap, Service,
  Ingress), enforcing gating conditions, and implementing cleanup via TTL.

- `traffic-routing`: The traffic dial system. Specifies behavior and integration
  for three traffic modes: `none` (experiment pods not in production Service,
  isolated), `split` (weighted canary routing via Ingress), and `all`
  (experiment pods in production Service, shared pool).

### Modified Capabilities

(None—this is a greenfield feature.)

## Impact

- **New CRD**: `experiments.experimental.k8s.io/v1` (or similar) added to
  clusters running the controller.
- **New controller**: Runs as a Deployment in the cluster, watching Experiments
  and reconciling resources.
- **User API surface**: Teams declare `Experiment` resources in Git or via
  kubectl instead of maintaining Helm templates.
- **Cleanup**: Automatic via TTL and garbage collection, not dependent on Helm
  releases.
- **Workload support**: Deployments and StatefulSets both supported; initial
  feature set focuses on stateless and stateful workloads with no special
  persistence requirements (StatefulSets with PVC changes deferred).
