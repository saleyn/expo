## REMOVED Requirements

### Requirement: Canary Ingress requires explicit host for multi-experiment isolation

**Reason**: The rule that a host carries one `split` Experiment is replaced by
shared hosts within a per-host budget. The explicit-host rule moves to the new
requirement unchanged.

**Migration**: Experiments that already hold a host keep it. Their routing is
unchanged, and they can now be joined by other Experiments on the same host while
the host's total stays within 20.

## ADDED Requirements

### Requirement: Split Experiments declare a host and may share it

When an Experiment uses `traffic: split`, it MUST specify a `host` field. If the
host is omitted and multiple experiments want `split` mode, the controller SHALL
reject all but one and provide clear error messages. Several `split` Experiments
in the same namespace MAY share a hostname, subject to the per-host budget. Each
one's routing applies to that hostname only, and each receives its own
`trafficPercent` share of the traffic on that hostname.

#### Scenario: Canary Ingress uses specified host
- **WHEN** an Experiment with `traffic: split` specifies `host:
  api.staging.example.com`
- **THEN** the backend's weighted routing applies to that hostname only

#### Scenario: Multiple experiments can use split on different hosts
- **WHEN** two Experiments both use `traffic: split` with different hosts
  (`api.example.com` and `api-alt.example.com`)
- **THEN** both are active and each experiment's routing applies to its
  respective host

#### Scenario: Two experiments share a host within the budget
- **WHEN** two Experiments in one namespace use `traffic: split` on the same
  `host`, with `trafficPercent` 5 and 10
- **THEN** both are active under either backend
- **AND** each receives its own share of traffic on that host

### Requirement: Per-host traffic budget for split Experiments

The sum of `trafficPercent` across the active `split` Experiments on one host
SHALL NOT exceed 20. The controller SHALL check the budget when an Experiment
starts routing, not only when it is created, so a limit changed after creation
still applies. An Experiment that would exceed the budget SHALL NOT start
routing, and SHALL report the refusal in its conditions with a reason.

#### Scenario: Experiment within the budget starts routing
- **WHEN** a `split` Experiment with `trafficPercent: 10` starts on a host whose
  active split Experiments total 5
- **THEN** it starts routing and the host's total is 15

#### Scenario: Experiment over the budget is refused at start
- **WHEN** a `split` Experiment with `trafficPercent: 10` starts on a host whose
  active split Experiments total 15
- **THEN** it does not start routing
- **AND** its `TrafficRouted` condition is `False` with a reason naming the
  budget, and the total of 25 is never routed

#### Scenario: Budget is checked when routing starts
- **WHEN** an Experiment is created with `trafficPercent: 10` on a host whose
  active split Experiments total 15, and the host's active Experiments later
  stop, freeing budget
- **THEN** the Experiment starts routing once the total is at most 10 more than
  the remaining split Experiments on that host

#### Scenario: Budget applies per host, not per namespace
- **WHEN** two split Experiments use different hosts, each with `trafficPercent:
  20`
- **THEN** both start routing, because each host's total is 20
