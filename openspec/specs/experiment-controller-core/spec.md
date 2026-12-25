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

### Requirement: Controller validates experiment naming convention

The controller MUST validate that every `Experiment` resource follows the naming convention `experiment-dyn-*` for dynamic mode experiments. Any CR that does not match this pattern MUST be rejected at admission time with a clear validation error message.

#### Scenario: Valid naming convention is accepted
- **WHEN** a user creates an Experiment named `experiment-dyn-checkout-v2`
- **THEN** the resource is accepted and reconciliation proceeds

#### Scenario: Invalid naming convention is rejected
- **WHEN** a user creates an Experiment named `checkout-v2` (missing prefix)
- **THEN** the resource is rejected at admission time with error "Experiment name must follow convention: experiment-dyn-*"

#### Scenario: Synced mode resources are not validated as dynamic mode
- **WHEN** synced-mode resources (plain Deployments with `gitops` ownership label) exist in the cluster
- **THEN** they are not subjected to the `experiment-dyn-*` naming validation (they follow `experiment-syn-*` convention instead)

### Requirement: Controller validates cluster targeting

The controller MUST validate that the `targetClusters` list in an Experiment spec contains only valid cluster names. If `targetClusters` contains a name that is not in the known cluster list, the reconciliation MUST fail with a detailed error message explaining which cluster name is invalid and listing the valid options.

#### Scenario: Valid cluster names are accepted
- **WHEN** an Experiment specifies `targetClusters: [staging-eu, staging-us]` and both are configured
- **THEN** the experiment reconciles normally

#### Scenario: Invalid cluster name is rejected
- **WHEN** an Experiment specifies `targetClusters: [us-west-99]` and that cluster is not configured
- **THEN** reconciliation fails with status condition `SpecValid: false` and message "Invalid cluster name 'us-west-99'. Valid clusters: staging-eu, staging-us, production"

#### Scenario: Typo in cluster name is caught
- **WHEN** an Experiment specifies `targetClusters: [staging-eu-1]` but the configured name is `staging-eu`
- **THEN** reconciliation fails immediately with clear error about the typo

### Requirement: Controller validates baseline pod selection

If an Experiment specifies `baselineSelector`, the controller MUST validate that at least one pod matching the selector exists before attempting to copy its template. If no matching pods exist, reconciliation MUST fail with a clear error indicating which labels were searched for.

#### Scenario: Valid baseline pod selection succeeds
- **WHEN** an Experiment specifies `baselineSelector: { app: my-service }` and production pods with that label exist
- **THEN** the template is copied and reconciliation continues

#### Scenario: No matching baseline pods causes reconciliation to fail
- **WHEN** an Experiment specifies `baselineSelector: { app: nonexistent-service }` and no pods match
- **THEN** reconciliation fails with status condition `SpecValid: false` and message "No pods found matching selector: app=nonexistent-service"

#### Scenario: Baseline pod selection is optional
- **WHEN** an Experiment omits `baselineSelector`
- **THEN** reconciliation proceeds with a minimal default pod template

### Requirement: Controller sets ControllerActive status condition

The controller MUST set a `ControllerActive` status condition on every `Experiment` resource to signal that the controller is running and processing it. This condition MUST be set to `true` during active reconciliation and updated within 30 seconds of any CR change. If the controller crashes or is restarted, the condition reflects the current state.

#### Scenario: ControllerActive reflects active reconciliation
- **WHEN** a user creates an Experiment
- **THEN** within 30 seconds, the status shows `conditions: { ControllerActive: true }`

#### Scenario: ControllerActive reflects controller downtime
- **WHEN** the controller pod is restarted or becomes unavailable
- **THEN** ControllerActive remains stale (not updated) and developers checking `kubectl describe experiment` see the condition is old, indicating the controller is not active

#### Scenario: ControllerActive updates on CR changes
- **WHEN** a user patches an Experiment (e.g., changes trafficPercent)
- **THEN** the ControllerActive condition is refreshed within 30 seconds

### Requirement: Controller sets SpecValid status condition

The controller MUST set a `SpecValid` status condition to report whether the Experiment spec is valid and can be reconciled. If validation fails (invalid traffic mode, missing host for split mode, invalid cluster name, baseline pod not found, etc.), `SpecValid` MUST be `false` with a detailed message explaining the specific error.

#### Scenario: Valid spec shows SpecValid true
- **WHEN** an Experiment has all required fields and passes all validation checks
- **THEN** status shows `conditions: { SpecValid: true }`

#### Scenario: Invalid traffic mode shows SpecValid false
- **WHEN** an Experiment specifies `traffic: drift` (invalid mode)
- **THEN** status shows `conditions: { SpecValid: false, message: "Invalid traffic mode 'drift': must be 'none', 'split', or 'all'" }`

#### Scenario: Missing host for split mode shows SpecValid false
- **WHEN** an Experiment has `traffic: split` but omits the `host` field
- **THEN** status shows `conditions: { SpecValid: false, message: "Traffic mode 'split' requires 'host' field" }`

### Requirement: Controller sets ResourcesCreated status condition

The controller MUST set a `ResourcesCreated` status condition to track whether the underlying Deployment or StatefulSet has been successfully created. If creation is pending, `ResourcesCreated` is `false` with message "Waiting for Deployment creation". If creation failed, the message explains why (quota exceeded, invalid image, etc.).

#### Scenario: Pending resource creation shows ResourcesCreated false
- **WHEN** an Experiment is first created and the workload has not yet been created
- **THEN** status shows `conditions: { ResourcesCreated: false, message: "Waiting for Deployment creation" }`

#### Scenario: Successful resource creation shows ResourcesCreated true
- **WHEN** the workload is created and running
- **THEN** status shows `conditions: { ResourcesCreated: true }`

#### Scenario: Resource creation failure is reported
- **WHEN** the workload creation fails (e.g., due to quota exceeded, invalid image pull)
- **THEN** status shows `conditions: { ResourcesCreated: false, message: "Deployment creation failed: exceeded pod quota" }`

### Requirement: Controller sets TrafficRouted status condition

The controller MUST set a `TrafficRouted` status condition to track whether traffic routing resources (Service and Ingress for split/all modes) have been successfully created. For `traffic: none` experiments, this condition MUST be `true` (no routing needed). For split/all modes, it reflects creation status.

#### Scenario: No traffic mode does not require routing
- **WHEN** an Experiment has `traffic: none`
- **THEN** status shows `conditions: { TrafficRouted: true }` (routing not required, so condition passes)

#### Scenario: Canary routing creation is tracked
- **WHEN** an Experiment with `traffic: split` is being reconciled
- **THEN** status shows `conditions: { TrafficRouted: false, message: "Waiting for Ingress creation" }` until the Ingress is created

#### Scenario: Canary conflict is reported in TrafficRouted
- **WHEN** a second Experiment with `traffic: split` tries to use the same host as an existing canary
- **THEN** status shows `conditions: { TrafficRouted: false, message: "Cannot create Ingress: another experiment already has canary on api.example.com" }`

### Requirement: Controller sets Ready status condition

The controller MUST set a `Ready` status condition as an aggregate signal that the experiment is fully reconciled and working. `Ready` is `true` only when all other conditions are satisfied: spec is valid, workload is created, traffic routing is configured, and pod replicas are healthy.

Pod replicas are healthy when the workload's rollout of the current spec is complete and at least the desired number of pods are ready. Pods of an earlier revision MUST NOT count as healthy replicas of the current spec. A workload that requests zero replicas is healthy.

The controller MUST re-evaluate `Ready` on every pass of an enabled experiment, including a pass that stops at a failed prerequisite. When only pod health is missing, the reason MUST be `PodsNotReady`; when another prerequisite fails, the reason MUST be `PrerequisitesPending`. Pod health MUST NOT change `phase` or `TrafficRouted`.

#### Scenario: Experiment is fully ready
- **WHEN** all previous conditions are satisfied and pod replicas are running
- **THEN** status shows `conditions: { Ready: true }`

#### Scenario: Experiment is not ready when any prerequisite fails
- **WHEN** SpecValid is `false` or ResourcesCreated is `false`
- **THEN** status shows `conditions: { Ready: false }` (reflects the first failing prerequisite)

#### Scenario: Experiment becomes ready after resolving validation error
- **WHEN** an Experiment starts with invalid spec, then user corrects it
- **THEN** status updates from `Ready: false` → `SpecValid: true` → `Ready: true` as fixes are applied

#### Scenario: Ready experiment loses a prerequisite
- **WHEN** an Experiment with `Ready: true` reconciles and TrafficRouted becomes `false`
- **THEN** status shows `Ready: false` with reason `PrerequisitesPending`

#### Scenario: Pods are not ready
- **WHEN** the other prerequisites are satisfied and 1 of 2 desired pods is ready
- **THEN** status shows `Ready: false` with reason `PodsNotReady` and a message with the ready and desired counts
- **AND** `Ready` becomes `true` without a spec change once both pods are ready

#### Scenario: New revision crashes while old pods still run
- **WHEN** a ready Experiment changes its image and the new pods never become ready, while pods of the earlier revision keep running
- **THEN** status shows `Ready: false` with reason `PodsNotReady`

### Requirement: Controller provides early validation in admission webhook

The controller's admission webhook MUST validate Experiment specs at admission time before they are stored in etcd. Validation failures MUST be rejected immediately with a clear error message. Early validation for:
- Naming convention (`experiment-dyn-*`)
- Traffic mode is one of: `none`, `split`, `all`
- If traffic mode is `split` or `all`, `host` field is required
- Workload type is one of: `Deployment`, `StatefulSet`

#### Scenario: Admission webhook rejects invalid traffic mode
- **WHEN** a user applies an Experiment with `traffic: drift`
- **THEN** kubectl rejects the resource immediately with error "Invalid value 'drift': traffic must be 'none', 'split', or 'all'"

#### Scenario: Admission webhook rejects missing host for split mode
- **WHEN** a user applies an Experiment with `traffic: split` but no `host` field
- **THEN** kubectl rejects the resource immediately with error "host field is required when traffic mode is 'split'"

#### Scenario: Admission webhook accepts valid experiment
- **WHEN** a user applies a valid Experiment with correct naming, traffic mode, and all required fields
- **THEN** kubectl accepts and stores the resource
