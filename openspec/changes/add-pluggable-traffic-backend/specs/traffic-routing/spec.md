# Spec Delta

## MODIFIED Requirements

### Requirement: Traffic mode `split` (manual canary via weighted Ingress)

When `traffic: split`, the controller SHALL create a Service and weighted routing
through the operator-configured traffic backend so that a percentage of traffic
(specified by `trafficPercent`) reaches experiment pods. Production traffic is
weighted so that:
- `trafficPercent` of requests go to the experiment Service
- `(100 - trafficPercent)` of requests go to the production Service

The weighted routing is realized by the active backend: the `nginx` backend
creates a canary Ingress using ingress-nginx canary annotations (e.g.,
`nginx.ingress.kubernetes.io/canary: true`); the `gateway` backend adds the
experiment Service as a weighted `backendRef` to the production Gateway API
`HTTPRoute` for the host. The backend is chosen by
the operator and does not change the experiment file. See the `traffic-backend`
capability.

#### Scenario: Canary Ingress routes traffic by percentage
- **WHEN** an Experiment with `traffic: split`, `trafficPercent: 10`, and `host:
  api.example.com` is created
- **THEN** the active backend creates weighted routing for that host (a canary
  Ingress named `<name>-canary` with weight 10 under `nginx`, or a 10% experiment
  weight on the production `HTTPRoute` under `gateway`)
- **AND** 10% of requests to `api.example.com` are routed to the experiment
  Service
- **AND** 90% are routed to the production Service

#### Scenario: trafficPercent can be adjusted
- **WHEN** an Experiment with `traffic: split` has its `trafficPercent` changed
  from 10 to 25
- **THEN** the backend's routing weight is updated within 5 seconds
- **AND** traffic shifts to 25% of requests

#### Scenario: Traffic percentage returns to production on disablement
- **WHEN** an Experiment with `traffic: split` is disabled (enabled: false)
- **THEN** the routing the active backend set up is undone (the canary Ingress
  is deleted, or the production `HTTPRoute` is restored)
- **AND** all traffic flows to the production Service

### Requirement: Canary Ingress requires explicit host for multi-experiment isolation

When an Experiment uses `traffic: split`, it MUST specify a `host` field. If the
host is omitted and multiple experiments want `split` mode, the controller SHALL
reject all but one and provide clear error messages. Only one experiment can use
`split` on a given hostname at any time, regardless of the active traffic
backend.

#### Scenario: Canary Ingress uses specified host
- **WHEN** an Experiment with `traffic: split` specifies `host:
  api.staging.example.com`
- **THEN** the backend's weighted routing applies to that hostname only

#### Scenario: Multiple experiments can use split on different hosts
- **WHEN** two Experiments both use `traffic: split` with different hosts
  (`api.example.com` and `api-alt.example.com`)
- **THEN** both are active and each experiment's routing applies to its
  respective host

#### Scenario: Two experiments cannot share a host
- **WHEN** a second Experiment requests `traffic: split` on a `host` already used
  by an active `split` Experiment
- **THEN** the controller rejects the second one with a clear message, under
  either backend
