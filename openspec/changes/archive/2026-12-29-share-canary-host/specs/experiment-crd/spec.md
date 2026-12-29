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
  production pods. Used for traffic routing and validation.
- `traffic` (enum: `none`, `split`, `all`, optional, default `none`): Traffic
  mode (see traffic-routing spec).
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
