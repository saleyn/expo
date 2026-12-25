# Spec Delta

## MODIFIED Requirements

### Requirement: Experiment status reflects resource state

An `Experiment` resource MUST have a status subresource with the following
fields:

- `phase` (enum: `Pending`, `Running`, `Disabled`, `Failed`): Current lifecycle
  phase.
- `podsReady` (string): Human-readable pod readiness (e.g., `2/2`).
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
- `message` (string, optional): Human-readable status message.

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
