# experiment-crd Specification

## Purpose

Defines the `Experiment` custom resource that users declare to run experimental
code alongside production workloads, controlling replica count, image,
configuration, traffic exposure, and automatic cleanup.

## Requirements

### Requirement: Experiment CRD exists and is valid

The system SHALL provide a Kubernetes CustomResourceDefinition named
`experiments.experimental.k8s.io` with API version `v1`. The CRD SHALL be
installed in the cluster and MUST accept `Experiment` resources in the
`experimental.k8s.io/v1` API group.

#### Scenario: CRD is installed
- **WHEN** a cluster has the experiment controller running
- **THEN** `kubectl api-resources` includes `experiments` with API group
  `experimental.k8s.io`

### Requirement: Experiment resource schema

An `Experiment` resource MUST include the following spec fields:

- `branch` (string, required): Git branch name or image tag identifier (e.g.,
  `feature/checkout-v2`).
- `image` (string, optional): Container image URI. If omitted, derived from
  registry + branch name.
- `replicas` (integer, optional, default 1): Number of pod replicas for the
  experiment.
- `workloadType` (enum: `Deployment` or `StatefulSet`, required): Type of
  workload to create.
- `baselineSelector` (map[string]string, optional): Label selector to identify
  production pods. Used for the pod template and validation.
- `traffic` (enum: `none` or `split`, optional, default `none`): Traffic mode
  (see traffic-routing spec).
- `trafficPercent` (integer, optional, default 10): Percentage of traffic for
  `split` mode (0-100).
- `config` (map[string]string, optional): Configuration key-value pairs as a
  ConfigMap. Experiment pods receive these as environment variables or mounted
  files.
- `enabled` (boolean, optional, default true): Whether the experiment is active.
  When false, resources are removed.
- `ttl` (duration string, optional): Time-to-live. After this duration from
  creation, the experiment is automatically disabled and cleaned up (e.g., `7d`,
  `48h`).
- `targetClusters` ([]string, optional): List of cluster names where the
  experiment runs. If empty, runs on all clusters.
- `host` (string, optional): Hostname whose traffic `split` mode divides. Required
  for `split`. Several experiments in a namespace can name the same one, within
  its traffic budget.

#### Scenario: Experiment resource is valid
- **WHEN** a user creates an `Experiment` with required fields (branch,
  workloadType) and optional defaults
- **THEN** the resource is accepted and stored in etcd with status `phase:
  Pending`

#### Scenario: Experiment resource with explicit image
- **WHEN** a user specifies both `branch` and `image` fields
- **THEN** the `image` field takes precedence and is used instead of deriving
  from branch

#### Scenario: Experiment resource with traffic all is rejected
- **WHEN** a user applies an `Experiment` with `traffic: all`
- **THEN** the API server rejects it, because `all` is not a value of the
  `traffic` enum

### Requirement: Experiment status reflects resource state

An `Experiment` resource MUST have a status subresource with the following
fields:

- `phase` (enum: `Pending`, `Running`, `Disabled`, `Failed`): Current lifecycle
  phase.
- `podsReady` (string): Human-readable pod readiness (e.g., `2/2`). Unset while
  the experiment is disabled.
- `trafficServing` (string): For `split` mode, the actual traffic percentage
  being served (e.g., `10%`).
- `conditions` ([]Condition): Detailed status conditions (e.g., `Reconciling`,
  `ConfigValid`, `TrafficRouted`).
- `traffic` (object, optional): Observed traffic routing facts.
  - `backend` (string): The traffic backend in effect for this experiment
    (`nginx` or `gateway`).
  - `route` (object, optional): For the `gateway` backend in `split` mode, the
    production route that was examined.
    - `name` (string): The matched `HTTPRoute` name.
    - `parentRef` (string): The parent Gateway examined, as `namespace/name`.
- `observedGeneration` (integer): Matches the resource's metadata.generation
  when status is current.
- `autoDisabled` (object, optional): The merge or branch deletion that stopped the
  experiment, with `reason`, `branch` and `time`.
- `message` (string, optional): Why the experiment waits, failed or was stopped.
  Empty while it is `Running`.

#### Scenario: Experiment status updates as pods reconcile
- **WHEN** an `Experiment` is created and the controller creates underlying pods
- **THEN** status.phase transitions to `Running` and status.podsReady reflects
  the actual count (e.g., `2/2`)

#### Scenario: Experiment status reflects failures
- **WHEN** the controller encounters a reconciliation error (e.g., invalid
  ConfigMap data, conflicting canary Ingress)
- **THEN** status.phase becomes `Failed` and status.message describes the error

#### Scenario: Status records the traffic backend
- **WHEN** an `Experiment` is reconciled under a configured traffic backend
- **THEN** status.traffic.backend names that backend (`nginx` or `gateway`)

### Requirement: CRD validation accepts valid experiments and rejects invalid ones

The CRD schema MUST include OpenAPI validation rules that:
- Require `branch` and `workloadType` fields.
- Reject `trafficPercent` values outside 0-100 for `split` mode.
- Reject `ttl` with invalid duration format.
- Reject `traffic: split` with no `host`.

#### Scenario: Valid experiment is accepted
- **WHEN** a user creates an Experiment with `branch: feature/test` and
  `workloadType: Deployment`
- **THEN** validation passes and the resource is created

#### Scenario: Invalid traffic percentage is rejected
- **WHEN** a user creates an Experiment with `traffic: split` and
  `trafficPercent: 150`
- **THEN** validation fails with an error message describing the range
  requirement

### Requirement: Experiment resource is namespaced

An `Experiment` MUST be a namespaced resource. Each experiment exists in a
Kubernetes namespace and is isolated from experiments in other namespaces.

#### Scenario: Experiments in different namespaces are independent
- **WHEN** two users create experiments with the same name in different
  namespaces
- **THEN** both resources coexist and are managed independently

### Requirement: Experiment spec has user pinning fields

An `Experiment` spec SHALL accept two optional fields: `splitBy` (enum: `request`
or `user`, default `request`), which says whether `trafficPercent` is a share of
requests or of users, and `selectByHeader` (boolean, default `false`), which lets
requests choose the experiment by name. They apply to `split` mode only; `expo
lint` SHALL warn when one differs from its default in another mode.

#### Scenario: Fields are omitted
- **WHEN** a user creates a `split` Experiment without the two fields
- **THEN** it is routed by weight, and requests cannot choose it by name

#### Scenario: Unknown value
- **WHEN** a user applies an Experiment with `splitBy: session`
- **THEN** the API server rejects it

#### Scenario: Field set outside split mode
- **WHEN** `expo lint` reads an experiment with `traffic: none` and
  `selectByHeader: true`
- **THEN** it prints a warning that names the field

### Requirement: User pinning fields need the gateway backend

Admission and `expo lint` SHALL reject `splitBy: user` and `selectByHeader: true`
when the active backend is `nginx`, and for an experiment in synced mode, with a
message that names the field.

#### Scenario: Active backend is nginx
- **WHEN** a user applies an Experiment with `selectByHeader: true` and the active
  backend is `nginx`
- **THEN** admission rejects it, and names `selectByHeader` and the backend

#### Scenario: Synced experiment
- **WHEN** `expo lint` reads an experiment with `mode: synced` and `splitBy: user`
- **THEN** it reports an error that names `splitBy`

### Requirement: Experiment status lists the buckets

The status of a sticky Experiment SHALL list the buckets that it owns, so that an
operator can tell which users get it.

#### Scenario: Buckets are visible
- **WHEN** a sticky Experiment with `trafficPercent: 10` is routed
- **THEN** its status lists 10 buckets, and no other Experiment on the host lists
  any of them
