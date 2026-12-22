# Spec Delta: experiment-controller-core

## ADDED Requirements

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

#### Scenario: Experiment is fully ready
- **WHEN** all previous conditions are satisfied and pod replicas are running
- **THEN** status shows `conditions: { Ready: true }`

#### Scenario: Experiment is not ready when any prerequisite fails
- **WHEN** SpecValid is `false` or ResourcesCreated is `false`
- **THEN** status shows `conditions: { Ready: false }` (reflects the first failing prerequisite)

#### Scenario: Experiment becomes ready after resolving validation error
- **WHEN** an Experiment starts with invalid spec, then user corrects it
- **THEN** status updates from `Ready: false` → `SpecValid: true` → `Ready: true` as fixes are applied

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

