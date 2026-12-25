# Spec Delta

## MODIFIED Requirements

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
