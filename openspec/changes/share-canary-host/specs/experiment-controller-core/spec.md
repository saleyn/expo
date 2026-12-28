## REMOVED Requirements

### Requirement: Controller validates single canary per host

**Reason**: Several `split` Experiments can share a host within its traffic
budget. The rules on which Experiment keeps its traffic move to the new
requirement below.

**Migration**: None. An Experiment that was refused because of another one on its
host starts routing when its share fits the budget.

## ADDED Requirements

### Requirement: Controller refuses split Experiments over the host budget

When an Experiment with `traffic: split` would take its host over the traffic
budget defined in `traffic-routing`, the controller SHALL set its status to
`Failed` with a clear message, and SHALL remove any split routing it had. The
Experiments that already route SHALL keep their status and traffic. The
controller MUST reconcile the refused Experiment when budget becomes free.

#### Scenario: Refusal leaves the others alone
- **WHEN** an Experiment is refused because the others on its host use the budget
- **THEN** its phase is `Failed`
- **AND** the others keep their status and their traffic

#### Scenario: Running experiment raised over the budget
- **WHEN** the `trafficPercent` of a routing Experiment is raised so that its host
  would exceed the budget
- **THEN** the Experiment gets no split traffic, and its share is not capped at the
  budget

#### Scenario: Experiment that cannot use the host holds no budget
- **WHEN** an Experiment on a host has a spec error or targets only other clusters
- **THEN** its `trafficPercent` does not count against the budget of that host

## MODIFIED Requirements

### Requirement: Controller provides clear error reporting

When reconciliation fails (e.g., due to validation errors, conflicting
resources, permission issues), the controller MUST report the error in the
`Experiment` resource's status with a clear, actionable message that helps the
user understand and fix the issue.

#### Scenario: User sees error when canary conflicts
- **WHEN** a user creates an Experiment with `traffic: split` and
  `trafficPercent: 10` while others on the same host use 15 of its budget of 20
- **THEN** the Experiment status shows `phase: Failed` and a message like "Host
  api.example.com has 15% of its 20% traffic budget in use; this experiment needs
  10%"

### Requirement: Controller sets TrafficRouted status condition

The controller MUST set a `TrafficRouted` status condition to track whether
traffic routing resources (Service and Ingress for split/all modes) have been
successfully created. For `traffic: none` experiments, this condition MUST be
`true` (no routing needed). For split/all modes, it reflects creation status.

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
