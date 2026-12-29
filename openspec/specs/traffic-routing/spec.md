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
- the rest go to the production Service, less the shares of other `split`
  Experiments on the same host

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

### Requirement: Outbound traffic from experiment pods is unrestricted

Experiment pods MAY call databases, queues, and external APIs. The traffic modes
control inbound user traffic only, not outbound connections. Teams using `all`
or `split` modes MUST ensure experiments do not corrupt shared state (via
feature flags, staging databases, or other isolation mechanisms).

#### Scenario: Experiment pod makes database call
- **WHEN** an experiment pod queries a database
- **THEN** the call succeeds and reaches the database regardless of traffic mode
  (this is unrestricted)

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

The sum of `trafficPercent` across the active `split` Experiments on one host,
also when there is only one, SHALL NOT exceed the budget of the host. The
controller SHALL check it when an Experiment starts routing, not only at
creation. An Experiment that would exceed it SHALL NOT start routing, and SHALL
report the refusal in its conditions with a reason.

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

#### Scenario: Single experiment over the default budget
- **WHEN** a `split` Experiment with `trafficPercent: 50` is alone on a host whose
  production object has no budget annotation
- **THEN** it does not start routing

#### Scenario: Budget is checked when routing starts
- **WHEN** an Experiment is created with `trafficPercent: 10` on a host whose
  active split Experiments total 15, and the host's active Experiments later
  stop, freeing budget
- **THEN** the Experiment starts routing once its share and those of the
  remaining split Experiments are within the budget

#### Scenario: Budget applies per host, not per namespace
- **WHEN** two split Experiments use different hosts, each with a budget of 20 and
  `trafficPercent: 20`
- **THEN** both start routing, because each host's total is 20

### Requirement: Operator sets the traffic budget of an application

The operator of an application SHALL be able to set the budget of its hosts with
the annotation `expo.aleynikov.org/max-traffic-percent`, a whole number from 0 to
100, on the production Ingress or `HTTPRoute`. Nothing in an Experiment SHALL
change the budget. An invalid value SHALL leave the default in effect.

#### Scenario: Operator raises the budget of one application
- **WHEN** the production Ingress or `HTTPRoute` of that host is annotated
  `expo.aleynikov.org/max-traffic-percent: "50"`
- **THEN** the Experiment starts routing at 50%
- **AND** the budget of other hosts does not change

#### Scenario: Experiment cannot raise its own budget
- **WHEN** an Experiment with `trafficPercent: 50` carries the annotation itself
  and the production object of its host does not
- **THEN** it is refused, as without the annotation

#### Scenario: Operator lowers the budget below a running share
- **WHEN** the annotation is lowered to 40 while an Experiment routes 50%
- **THEN** the Experiment is taken out of traffic and reports the refusal

### Requirement: Default traffic budget of a cluster

The manager SHALL accept the flag `--default-host-traffic-percent`, from 0 to 50,
as the budget of every host whose production object sets none. It SHALL be 20 when
unset. The manager SHALL refuse to start with a value over 50, so that a higher
budget is only ever allowed for one application at a time.

#### Scenario: Cluster with a stricter default
- **WHEN** the manager runs with `--default-host-traffic-percent=5` and a `split`
  Experiment with `trafficPercent: 10` names a host without the annotation
- **THEN** the Experiment is refused, and the message gives the budget as 5%

#### Scenario: Cluster with a higher default
- **WHEN** the manager runs with `--default-host-traffic-percent=40` and a `split`
  Experiment with `trafficPercent: 40` is alone on a host without the annotation
- **THEN** the Experiment starts routing

#### Scenario: Annotation overrides a stricter default
- **WHEN** the production object of that host is annotated
  `expo.aleynikov.org/max-traffic-percent: "10"`
- **THEN** the Experiment starts routing

#### Scenario: Default over the limit
- **WHEN** the manager is started with `--default-host-traffic-percent=51`
- **THEN** it exits with an error that names the annotation
