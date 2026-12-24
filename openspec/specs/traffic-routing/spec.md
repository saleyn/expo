# traffic-routing Specification

## Purpose

Defines the three traffic modes that control how much user traffic reaches
experiment pods: `none` (isolated, no user traffic), `split` (manual canary with
weighted Ingress), and `all` (experiment pods join the production Service pool).

## Requirements

### Requirement: Traffic mode `none` (default, no routing)

When `traffic: none` (the default), experiment pods SHALL NOT receive user
traffic from the production Service. Experiment pods are isolated and can only
be accessed directly (by port-forward, direct DNS, service DNS within cluster,
or metrics scraping). They are not in the production Service endpoint pool.

#### Scenario: Experiment pods are not in production Service
- **WHEN** an Experiment with `traffic: none` is created and running
- **THEN** `kubectl get endpoints <production-service>` does NOT list the
  experiment pod IPs

#### Scenario: Experiment pods can be accessed directly
- **WHEN** an Experiment with `traffic: none` is running
- **THEN** a user can access the experiment pods via `kubectl port-forward` or
  direct pod DNS (pod.namespace.svc.cluster.local)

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

### Requirement: Traffic mode `all` (shared Service pool)

When `traffic: all`, experiment pods are added to the production Service
endpoint pool. Requests load-balance across stable and experiment pods together.
If there are `N` production replicas and `M` experiment replicas, roughly
`M/(N+M)` of traffic hits experiment pods.

#### Scenario: Experiment pods share production Service pool
- **WHEN** an Experiment with `traffic: all` has 2 replicas and production has 2
  replicas
- **THEN** `kubectl get endpoints <production-service>` lists all 4 pod IPs (2
  production + 2 experiment)
- **AND** traffic is roughly balanced 50/50 between production and experiment
  pods

#### Scenario: Traffic returns to production only on disablement
- **WHEN** an Experiment with `traffic: all` is disabled (enabled: false)
- **THEN** experiment pod IPs are removed from the production Service endpoint
  pool within 5 seconds
- **AND** all traffic flows to production pods only

### Requirement: Traffic modes require readiness probes to match

Experiment pods MUST pass the same readiness probe as production pods before
receiving traffic (in `split` and `all` modes). If an experiment pod fails the
readiness probe, it is removed from the Service (or canary Ingress) endpoint
pool.

#### Scenario: Experiment pod must pass readiness probe to receive traffic
- **WHEN** an Experiment with `traffic: split` is created
- **THEN** the experiment pod is not added to the canary Ingress endpoints until
  it passes the readiness probe

#### Scenario: Failed probe removes experiment from routing
- **WHEN** an experiment pod's readiness probe fails
- **THEN** it is removed from the Service endpoint pool (for `all` mode) or
  canary Ingress endpoints (for `split` mode) within the probe grace period

### Requirement: Traffic mode `none` is the default and safest starting point

When an Experiment omits the `traffic` field, it defaults to `traffic: none`.
Experiments start isolated with no user traffic.

#### Scenario: Omitted traffic field defaults to none
- **WHEN** an Experiment is created without specifying `traffic`
- **THEN** status indicates `traffic: none` and no user traffic reaches
  experiment pods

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

### Requirement: Outbound traffic from experiment pods is unrestricted

Experiment pods MAY call databases, queues, and external APIs. The traffic modes
control inbound user traffic only, not outbound connections. Teams using `all`
or `split` modes MUST ensure experiments do not corrupt shared state (via
feature flags, staging databases, or other isolation mechanisms).

#### Scenario: Experiment pod makes database call
- **WHEN** an experiment pod queries a database
- **THEN** the call succeeds and reaches the database regardless of traffic mode
  (this is unrestricted)
