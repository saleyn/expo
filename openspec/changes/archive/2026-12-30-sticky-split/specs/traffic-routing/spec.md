# Spec Delta

## MODIFIED Requirements

### Requirement: Traffic mode `split` (manual canary via weighted Ingress)

When `traffic: split`, the controller SHALL create a Service and weighted routing
through the operator-configured traffic backend so that a percentage of traffic
(specified by `trafficPercent`) reaches experiment pods. Production traffic is
weighted so that:
- `trafficPercent` of requests go to the experiment Service
- the rest go to the production Service, less the shares of other `split`
  Experiments on the same host

For an Experiment with `splitBy: user`, `trafficPercent` is a share of the users'
buckets instead of a share of requests; see the `sticky-split` capability.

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
  from 10 to 15
- **THEN** the backend's routing weight is updated within 5 seconds
- **AND** traffic shifts to 15% of requests

#### Scenario: Traffic percentage returns to production on disablement
- **WHEN** an Experiment with `traffic: split` is disabled (enabled: false)
- **THEN** the routing the active backend set up is undone (the canary Ingress
  is deleted, or the production `HTTPRoute` is restored)
- **AND** all traffic flows to the production Service

#### Scenario: Sticky experiment gets a share of users
- **WHEN** an Experiment with `traffic: split`, `trafficPercent: 10` and
  `splitBy: user` is routed
- **THEN** all requests of the users in its 10 buckets reach the experiment
- **AND** no request of another user does, unless a name or `match` rule selects it

### Requirement: Split Experiments declare a host and may share it

When an Experiment uses `traffic: split`, it MUST specify a `host` field. If the
host is omitted and multiple experiments want `split` mode, the controller SHALL
reject all but one and provide clear error messages. Several `split` Experiments
in the same namespace MAY share a hostname, subject to the per-host budget, when
those with a `trafficPercent` above 0 have the same `splitBy`. Each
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
