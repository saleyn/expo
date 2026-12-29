## REMOVED Requirements

### Requirement: All-mode experiments are rechecked periodically

`traffic: all` is removed, so the controller no longer rechecks experiments
because of their baseline pods in the production pool.

### Requirement: Controller withdraws an invalid experiment from traffic

Replaced by the split-only requirement below.

## MODIFIED Requirements

### Requirement: Controller provides early validation in admission webhook

The controller's admission webhook MUST validate Experiment specs at admission
time before they are stored in etcd. Validation failures MUST be rejected
immediately with a clear error message. Early validation for:
- Naming convention (`experiment-dyn-*`)
- Traffic mode is one of: `none`, `split`
- If traffic mode is `split`, `host` field is required
- Workload type is one of: `Deployment`, `StatefulSet`

#### Scenario: Admission webhook rejects invalid traffic mode
- **WHEN** a user applies an Experiment with `traffic: drift` or `traffic: all`
- **THEN** kubectl rejects the resource immediately with error "Invalid value
  'drift': traffic must be 'none' or 'split'"

#### Scenario: Admission webhook rejects missing host for split mode
- **WHEN** a user applies an Experiment with `traffic: split` but no `host`
  field
- **THEN** kubectl rejects the resource immediately with error "host field is
  required when traffic mode is 'split'"

#### Scenario: Admission webhook accepts valid experiment
- **WHEN** a user applies a valid Experiment with correct naming, traffic mode,
  and all required fields
- **THEN** kubectl accepts and stores the resource

### Requirement: Controller sets TrafficRouted status condition

The controller MUST set a `TrafficRouted` status condition to track whether
traffic routing resources (Service and Ingress for split mode) have been
successfully created. For `traffic: none` experiments, this condition MUST be
`true` (no routing needed). For split mode, it reflects creation status.

#### Scenario: No traffic mode does not require routing
- **WHEN** an Experiment has `traffic: none`
- **THEN** status shows `conditions: { TrafficRouted: true }` (routing not
  required, so condition passes)

#### Scenario: Canary routing creation is tracked
- **WHEN** an Experiment with `traffic: split` is being reconciled
- **THEN** status shows `conditions: { TrafficRouted: false, message: "Waiting
  for Ingress creation" }` until the Ingress is created

#### Scenario: Canary conflict is reported in TrafficRouted
- **WHEN** an Experiment with `traffic: split` would take its host over the
  traffic budget
- **THEN** its `TrafficRouted` condition is `False` with reason
  `HostBudgetExceeded` and a message with the budget, the share in use and the
  share that the Experiment needs

## ADDED Requirements

### Requirement: Controller withdraws an invalid split experiment from traffic

When validation of an enabled `split` experiment fails with a spec error (cluster
names, traffic mode, image policy, traffic limit, baseline selector), the
controller MUST set phase `Failed` and `SpecValid=False`, and MUST remove the
experiment's split routing. Its workload SHALL keep running without traffic. The
status MUST then report `trafficServing: "0%"` and `TrafficRouted=False`, and the
TTL MUST still apply.

#### Scenario: Baseline pods disappear under a running split experiment
- **WHEN** a running `split` Experiment's `baselineSelector` stops matching any
  pod
- **THEN** status shows `Failed` with `SpecValid=False` and reason
  `BaselineSelectorError`
- **AND** the split routing is removed, and the workload keeps running

#### Scenario: A split experiment's spec becomes invalid
- **WHEN** a running `split` Experiment changes to an image outside the allowed
  registries
- **THEN** status shows `Failed` with reason `ImagePolicyError`
- **AND** the split routing is removed, and the workload keeps running

### Requirement: Controller rechecks a missing baseline

An experiment that failed because of its baseline selector MUST be checked again
at least every 30 seconds. A failure to list baseline pods is not a spec error:
the controller SHALL return it for a retry and withdraw nothing.

#### Scenario: Baseline pods return
- **WHEN** an Experiment is `Failed` with reason `BaselineSelectorError` and pods
  that match its `baselineSelector` run again
- **THEN** the next check, at most 30 seconds later, reconciles it without the
  error

#### Scenario: Baseline pods cannot be listed
- **WHEN** listing the baseline pods of a running Experiment fails
- **THEN** the reconcile returns the error for a retry
- **AND** the Experiment keeps its split routing and its workload
