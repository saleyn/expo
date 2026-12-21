# experiment-controller-core Specification

## Purpose

Describes the reconciliation controller that watches `Experiment` resources and
creates, updates, and deletes the underlying Deployment or StatefulSet,
ConfigMap, Service, and Ingress resources to implement the experiment.

## Requirements

### Requirement: Controller watches Experiment resources

The controller MUST watch all `Experiment` resources in all namespaces (or be
scoped to a specific namespace if installed with namespace isolation). When an
`Experiment` is created, modified, or deleted, the controller MUST reconcile the
cluster state to match the declared experiment.

#### Scenario: Controller reconciles a new experiment
- **WHEN** a user creates an `Experiment` resource
- **THEN** the controller detects it and creates the underlying workload
  (Deployment or StatefulSet) within 5 seconds

#### Scenario: Controller responds to experiment deletion
- **WHEN** a user deletes an `Experiment` resource
- **THEN** the controller detects it and removes all associated resources
  (workload, ConfigMap, Service, Ingress) within 5 seconds

### Requirement: Controller creates workload from experiment spec

For each `Experiment`, the controller MUST create a Deployment or StatefulSet
(based on `workloadType`) with:

- Name: `experiment-<experiment-name>`
- Replicas: From `spec.replicas` (default 1)
- Container image: From `spec.image` or derived from `spec.branch`
- Labels: `app.kubernetes.io/name=<baseline-app>`, `experiment=true`,
  `experiment-name=<name>`, `experiment-source=<spec-file>` (when available)
- Pod template: Based on the production workload template (if `baselineSelector`
  is provided, copied from production pods; otherwise minimal default template)

The workload MUST NOT be in the production Service endpoint pool (this is
controlled by labels and traffic mode in traffic-routing spec).

#### Scenario: Deployment experiment is created
- **WHEN** an Experiment with `workloadType: Deployment` is created
- **THEN** a Deployment named `experiment-<name>` is created with matching
  replicas and image

#### Scenario: StatefulSet experiment is created
- **WHEN** an Experiment with `workloadType: StatefulSet` is created
- **THEN** a StatefulSet named `experiment-<name>` is created with ordinal pod
  naming and matching replicas

### Requirement: Controller creates ConfigMap for experiment config

If an `Experiment` specifies `config`, the controller MUST create a ConfigMap
named `experiment-<experiment-name>-config` in the same namespace with the
config data. The ConfigMap MUST be mounted into experiment pods as environment
variables or a volume (implementation detail per design.md).

#### Scenario: ConfigMap is created for experiment config
- **WHEN** an Experiment specifies `config: { FEATURE_FLAG: "true", LOG_LEVEL:
  "debug" }`
- **THEN** a ConfigMap named `experiment-<name>-config` is created with those
  key-value pairs

#### Scenario: No ConfigMap is created when config is empty
- **WHEN** an Experiment omits the `config` field
- **THEN** no ConfigMap is created for the experiment

### Requirement: Controller validates single canary per host

When an `Experiment` has `traffic: split`, the controller MUST enforce that only
one experiment uses `split` mode on the same hostname at a time. If a second
experiment tries to use `split` on that hostname, the controller SHALL reject
the reconciliation and set status to `Failed` with a clear error message.

#### Scenario: First canary experiment on a host succeeds
- **WHEN** an Experiment with `traffic: split` and `host: api.example.com` is
  created
- **THEN** the experiment status becomes `Running` and the canary Ingress is
  created

#### Scenario: Second canary experiment on the same host is rejected
- **WHEN** a second Experiment with `traffic: split` and `host: api.example.com`
  is created while the first is active
- **THEN** the second experiment status becomes `Failed` with message indicating
  a canary already exists on that host

### Requirement: Controller implements TTL and automatic cleanup

If an `Experiment` specifies a `ttl`, the controller MUST track the creation
timestamp and automatically disable the experiment when the TTL expires.
Disabling an experiment (by setting `enabled: false`) triggers reconciliation to
remove its resources.

#### Scenario: Experiment is auto-disabled after TTL
- **WHEN** an Experiment with `ttl: 24h` is created
- **THEN** after 24 hours, the controller automatically sets `enabled: false`
  (or deletes it, depending on implementation)
- **AND** all associated resources (workload, ConfigMap, Service, Ingress) are
  removed

#### Scenario: TTL does not trigger for experiment without ttl specified
- **WHEN** an Experiment omits the `ttl` field
- **THEN** the experiment remains active indefinitely until manually disabled

### Requirement: Controller respects cluster targeting

If an `Experiment` specifies `targetClusters`, the controller MUST only
reconcile the experiment on clusters whose name appears in that list. On
clusters not in the list, the experiment SHALL NOT be created even if the
resource exists in etcd.

#### Scenario: Experiment runs only on target clusters
- **WHEN** an Experiment specifies `targetClusters: [staging-eu, staging-us]`
  and the controller is deployed on three clusters (staging-eu, staging-us,
  production)
- **THEN** the experiment is reconciled on staging-eu and staging-us only, and
  not on production

### Requirement: Controller creates necessary supporting resources for traffic modes

The controller creates Service and Ingress resources based on the `traffic` mode
(details in traffic-routing spec). Resources for each traffic mode MUST be gated
by the same reconciliation condition as the workload: if an experiment is
disabled or deleted, all its supporting resources are also removed.

#### Scenario: Traffic resources are removed when experiment is disabled
- **WHEN** an Experiment with `traffic: split` is disabled (enabled: false or
  deleted)
- **THEN** the experiment Deployment/StatefulSet, ConfigMap, Service, and
  Ingress all are removed in a single reconciliation

### Requirement: Controller enforces gating conditions consistently

All resources created for an experiment (Deployment/StatefulSet, ConfigMap,
Service, Ingress) MUST be gated by the same set of conditions: `enabled: true`
AND `targetClusters` match current cluster. No resource created for an
experiment SHALL exist if the experiment is disabled or the cluster does not
match targetClusters.

#### Scenario: Partial resource removal does not occur
- **WHEN** an experiment is disabled
- **THEN** all its resources disappear in a single reconciliation, with no
  intermediate state where some resources remain orphaned

### Requirement: Controller provides clear error reporting

When reconciliation fails (e.g., due to validation errors, conflicting
resources, permission issues), the controller MUST report the error in the
`Experiment` resource's status with a clear, actionable message that helps the
user understand and fix the issue.

#### Scenario: User sees error when canary conflicts
- **WHEN** a user creates an Experiment with `traffic: split` while another
  canary is already active on the same host
- **THEN** the Experiment status shows `phase: Failed` and message like "Cannot
  use split mode: another experiment already has canary on api.example.com"
