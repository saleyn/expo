## MODIFIED Requirements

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
