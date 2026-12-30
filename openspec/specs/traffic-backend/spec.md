# traffic-backend Specification

## Purpose
Lets a cluster operator choose which data-plane realizes `split` mode traffic
weighting — ingress-nginx canary annotations or a Gateway API `HTTPRoute` — while
experiment authors write the same experiment file regardless of the choice.

## Requirements

### Requirement: Backend is selected by the operator, not the experiment

The controller SHALL read the active traffic backend from a manager-level
setting (`nginx`, `gateway`, or `auto`), not from any field of the Experiment.
The experiment file format SHALL be identical for every backend: no field of
`ExperimentSpec` names or implies a backend.

#### Scenario: Same experiment file runs on either backend
- **WHEN** an Experiment with `traffic: split`, `trafficPercent: 10`, `host:
  api.example.com` is applied to a cluster running the `nginx` backend, and the
  byte-identical file is applied to a cluster running the `gateway` backend
- **THEN** both clusters route ~10% of requests for that host to the experiment
- **AND** neither file contains any backend-specific field

#### Scenario: Operator sets the backend at install time
- **WHEN** the controller is started with the backend set to `gateway`
- **THEN** all `split` experiments in the cluster are realized on Gateway API
  routes
- **AND** changing the setting does not require editing any Experiment

### Requirement: `nginx` backend realizes split via canary Ingress

When the active backend is `nginx`, the controller SHALL realize `split` mode by
creating the experiment Service and a canary Ingress carrying the ingress-nginx
canary annotations, as the controller does today. When several split Experiments
share a host, the canary Ingress SHALL target one per-host splitter Service that
divides the host's canary traffic among those experiments by their
`trafficPercent` weights, because ingress-nginx sends canary traffic only to its
first alternative backend. While no pod of the splitter is ready, the controller
SHALL route one of those experiments directly and SHALL report the others as
waiting. `match` SHALL set the canary header/cookie annotations, and the
controller SHALL refuse a second experiment with `match` on a shared host.

#### Scenario: Canary Ingress is created on the nginx backend
- **WHEN** a `split` Experiment with `host: api.example.com` is reconciled under
  the `nginx` backend
- **THEN** a canary Ingress for that host is created with the weight and match
  annotations
- **AND** no Gateway API object is created

#### Scenario: Shared host routes through one splitter
- **WHEN** two `split` Experiments with `host: api.example.com`, `trafficPercent`
  5 and 10, are reconciled under the `nginx` backend
- **THEN** one canary Ingress for that host targets the per-host splitter Service
- **AND** the splitter sends about 5% of requests to the first experiment and
  about 10% to the second

#### Scenario: Splitter without a ready pod
- **WHEN** two `split` Experiments share a host and no pod of its splitter is
  ready
- **THEN** one of them has a canary Ingress that targets its own Service
- **AND** the other has `TrafficRouted=False` with reason `SplitterNotReady`

#### Scenario: Experiment joins a splitter that is in use
- **WHEN** a third `split` Experiment within the budget joins a host whose
  splitter has pods with the earlier configuration
- **THEN** the weight of the canary Ingress does not rise until those pods are gone
- **AND** the third has `TrafficRouted=False` with reason `SplitterNotReady` until
  then, while the others get no more than their shares

#### Scenario: Second match on a shared host
- **WHEN** a `split` Experiment with `match` shares a host with one that already
  has `match` under the `nginx` backend
- **THEN** it does not start routing, and its `TrafficRouted` condition names the
  other experiment

### Requirement: `gateway` backend realizes split on the production HTTPRoute

When the active backend is `gateway`, the controller SHALL realize `split` mode
by adding the experiment Service as a weighted backend to every rule of the
existing `HTTPRoute` for the experiment's `host`, at `trafficPercent` percent of
each rule, and SHALL NOT create a separate route. When several split Experiments
share a host, each SHALL add its own weighted backend to those rules, and the
production backends SHALL keep the remainder. `match` SHALL add rules to that
route sending matching requests to the experiment Service. For an Experiment with
`splitBy: user`, the controller SHALL add rules for the buckets it owns instead of
a weighted backend, and SHALL leave the weights of the production rules as they
are.

#### Scenario: Production route is weighted on the gateway backend
- **WHEN** a `split` Experiment with `host: api.example.com` and
  `trafficPercent: 10` is reconciled under the `gateway` backend, and one
  `HTTPRoute` in its namespace lists `api.example.com` in `spec.hostnames`
- **THEN** each rule of that route weights the experiment Service to 10% and its
  production backends to 90% in total
- **AND** no other `HTTPRoute` and no canary Ingress is created

#### Scenario: Shared host adds a weighted backend per experiment
- **WHEN** two `split` Experiments with `host: api.example.com`, `trafficPercent`
  5 and 10, are reconciled under the `gateway` backend
- **THEN** each rule of the route weights each experiment Service to its own
  percentage
- **AND** the production backends keep 85% in total

#### Scenario: trafficPercent change re-weights the route
- **WHEN** the Experiment's `trafficPercent` changes from 10 to 15
- **THEN** the route's rules weight the experiment Service to 15%

#### Scenario: Header match sends matching requests to the experiment
- **WHEN** the Experiment sets `match.header` `{name: X-Canary, value: "true"}`
- **THEN** requests to the host with `X-Canary: true` reach the experiment
  Service on every path the route serves
- **AND** other requests follow the weights

#### Scenario: Sticky experiment leaves the weights alone
- **WHEN** a sticky Experiment with `trafficPercent: 10` is reconciled under the
  `gateway` backend
- **THEN** the route has rules that send its buckets to the experiment Service
- **AND** the production rules keep their backends and weights

### Requirement: Gateway backend finds exactly one production route

The controller SHALL use the `HTTPRoute` in the experiment's namespace whose
`spec.hostnames` contains the experiment's `host`. If there is no such route,
the controller SHALL report `TrafficRouted=False` with reason `NoMatchingRoute`
naming the host. If more than one route lists
the host, the controller SHALL report `TrafficRouted=False` with reason
`TrafficConfigError` naming both routes. In both cases it SHALL NOT weight any
route, and SHALL restore a route that the experiment weighted before.

#### Scenario: A second route starts to list the host
- **WHEN** a running Experiment weights a route and another `HTTPRoute` that
  lists its host is created
- **THEN** the Experiment is `Failed` with reason `TrafficConfigError`
- **AND** the first route has its original weights

#### Scenario: No route serves the host
- **WHEN** the `gateway` backend is active and no `HTTPRoute` in the namespace
  lists the experiment's host
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `NoMatchingRoute` and a message naming the host
- **AND** no route is modified

#### Scenario: Several routes serve the host
- **WHEN** two `HTTPRoute`s in the namespace list the experiment's host
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `TrafficConfigError` naming both routes
- **AND** neither route is modified

### Requirement: Gateway backend restores the production route

When a `split` Experiment under the `gateway` backend is disabled, expires, is
deleted, or leaves `split` mode, the controller SHALL remove the experiment's
backends and rules from the production route and restore the weights it changed,
leaving the route as it was before the experiment. Rules that another writer
added, removed or reordered in the meantime SHALL NOT change which weights a rule
gets back. A rule whose backends another writer replaced in the meantime, without
those of experiments, SHALL be left as that writer left it. A rule in which only
weights were changed SHALL get the recorded weights back. A restore SHALL NOT leave
every production backend of a rule at weight 0: when nothing tells the original
weights, each backend SHALL get an equal share.

#### Scenario: Route is restored on disable
- **WHEN** a `split` Experiment that weighted a production route is disabled
- **THEN** the route has no backend or rule that refers to the experiment
  Service
- **AND** each rule's production weights equal their values before the
  experiment

#### Scenario: A rule was inserted while the experiment ran
- **WHEN** another writer inserts a rule at the front of the weighted route and
  the Experiment is then disabled
- **THEN** each production rule has the weights it had before the experiment

#### Scenario: Restoration is idempotent
- **WHEN** cleanup runs again after the route was already restored, or after the
  route was deleted
- **THEN** it succeeds without changing anything

#### Scenario: Backends were replaced by hand
- **WHEN** another writer replaces the backends of a weighted rule and the
  Experiment is then disabled
- **THEN** the rule has the backends and weights of that writer

#### Scenario: Weights alone were edited by hand
- **WHEN** another writer changes only the weights of a weighted rule and the
  Experiment is then disabled
- **THEN** the rule has the weights it had before the experiment

#### Scenario: The record is deleted at 100 percent
- **WHEN** an Experiment has 100 percent of a route, someone deletes the split
  annotation, and the Experiment is then disabled
- **THEN** the production backends of each rule have equal weights above 0

### Requirement: `auto` selects a backend from the cluster

When the backend is `auto`, the controller SHALL use the `gateway` backend when
the cluster serves the Gateway API `HTTPRoute` kind (`gateway.networking.k8s.io/v1`),
and otherwise fall back to the `nginx` backend. The choice SHALL be made once at
startup, and the resolved backend SHALL be observable in the manager log and in
the `TrafficRouted` condition of `split` Experiments.

#### Scenario: Auto resolves to gateway when available
- **WHEN** the backend is `auto` and the cluster serves the `HTTPRoute` kind
- **THEN** `split` experiments are realized on production `HTTPRoute`s

#### Scenario: Auto falls back to nginx
- **WHEN** the backend is `auto` and the Gateway API CRDs are absent
- **THEN** `split` experiments are realized as canary Ingresses

#### Scenario: Explicit gateway without the CRDs fails at startup
- **WHEN** the backend is `gateway` and the cluster does not serve the
  `HTTPRoute` kind
- **THEN** the manager exits at startup with an error naming the missing kind

### Requirement: Fields no backend can honor are rejected

The controller's admission webhook and `exp lint` SHALL reject (or warn on) an
Experiment that sets a `split` field the active backend cannot honor, so that an
accepted experiment file produces the same observable behavior on every backend
that accepts it.

#### Scenario: Backend-incompatible field is rejected
- **WHEN** an Experiment sets a `split` field that only one backend can honor and
  the other backend is active
- **THEN** the webhook rejects the Experiment, or `exp lint` reports it, with a
  message naming the field and the active backend

### Requirement: Gateway backend requires an accepting parent

Under the `gateway` backend, the controller SHALL write the experiment's weights
to the matched `HTTPRoute` only when at least one of its `status.parents[]`
entries has an `Accepted` condition of `True` and the parent Gateway is
`Programmed`: its `Programmed` condition is `True`, and, when the parentRef
names a listener with `sectionName`, that listener's `Programmed` condition is
`True` too. Until then the controller SHALL write no weights, and SHALL remove
any weights it previously wrote for the experiment. For a grouped experiment,
the same holds for the internal route's tag rules. Without an accepting parent,
the controller SHALL report `TrafficRouted=False` with reason
`ParentNotAccepted`, naming the examined parent. When the parent accepts the
route but is not Programmed, it SHALL report `ParentNotProgrammed`. Either way
the controller SHALL set the Experiment phase to `Pending` rather than `Failed`.
A parent Gateway object that cannot be found is not `Programmed`, so the same
rules apply: the controller reports `ParentNotProgrammed` and writes no weights.

#### Scenario: Parent accepts the route but is not Programmed
- **WHEN** a `split` Experiment's host matches one `HTTPRoute` whose accepting
  parent Gateway has a `Programmed` condition that is not `True`, or whose
  parentRef names a listener that is not `Programmed`
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `ParentNotProgrammed` and a message naming the parent
- **AND** the controller writes no weights for the experiment
- **AND** the Experiment phase is `Pending`

#### Scenario: Parent has not accepted the route
- **WHEN** a `split` Experiment's host matches one `HTTPRoute`, and no entry in
  that route's `status.parents[]` has `Accepted=True`
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `ParentNotAccepted` and a message naming the parent
- **AND** the Experiment phase is `Pending`
- **AND** the route carries no weights for the experiment: its rules are the
  platform's

#### Scenario: Traffic becomes ready when the parent accepts
- **WHEN** a route that previously reported `ParentNotAccepted` gains a
  `status.parents[]` entry with `Accepted=True`
- **THEN** the controller re-reconciles, writes the experiment's weights to the
  route, and the Experiment reports `TrafficRouted=True` with reason
  `TrafficReady`
- **AND** the Experiment phase is `Running`
- **AND** no change to the experiment file is required

#### Scenario: Parent withdraws acceptance after the split was applied
- **WHEN** a route whose `status.parents[]` entry had `Accepted=True` and a
  `split` Experiment weighting it gets an entry with `Accepted=False` or no
  `Accepted=True` entry
- **THEN** the controller removes the experiment's weights and tag rules from
  the route, and the Experiment reports `TrafficRouted=False` with reason
  `ParentNotAccepted`
- **AND** the Experiment phase is `Pending`

### Requirement: Split routing waits for a ready pod

On every backend, the controller SHALL write split routing (the canary Ingress
or the route weights and tag rules) only when at least one pod of the
experiment's workload is ready, and SHALL remove it when none is. While no pod
is ready, the controller SHALL report `TrafficRouted=False` with reason
`WorkloadNotReady` and set the phase to `Pending`. Under the `gateway` backend,
`ParentNotAccepted` and `ParentNotProgrammed` SHALL be reported before
`WorkloadNotReady`. A change in the workload's ready pods SHALL reconcile the
experiment.

#### Scenario: New split experiment before its pods are ready
- **WHEN** a `split` Experiment is created and none of its pods is ready
- **THEN** no canary Ingress exists and the route carries no weights for it
- **AND** the Experiment reports `TrafficRouted=False` with reason
  `WorkloadNotReady` and phase `Pending`

#### Scenario: Every pod stops being ready
- **WHEN** a routed `split` Experiment's workload reports zero ready pods
- **THEN** the controller removes its split routing and reports
  `WorkloadNotReady`
- **AND** writes it again once a pod is ready, with no spec change

### Requirement: Starting on a backend removes the other backend's routing

When the manager starts, as the leader, it SHALL remove the split routing that
the backend it does not use left: under `gateway`, the canary Ingresses that an
Experiment controls; under `nginx`, every experiment's split record, weights,
match rules and tag rules on HTTPRoutes, read from the API server without
starting an HTTPRoute informer. A cluster that does not serve the HTTPRoute
kind SHALL be treated as having nothing to remove. The sweep SHALL retry until
it succeeds or the manager stops.

#### Scenario: Switching from nginx to gateway
- **WHEN** the manager restarts with `--traffic-backend=gateway` while split
  experiments have canary Ingresses
- **THEN** the canary Ingresses are deleted, and each experiment gets its
  weights on the production route on its next pass

#### Scenario: Switching from gateway to nginx
- **WHEN** the manager restarts with `--traffic-backend=nginx` while
  production routes carry experiment weights
- **THEN** every route is restored, and each experiment gets a canary Ingress on
  its next pass

### Requirement: Gateway backend reports a missing HTTPRoute kind at reconcile

Under the `gateway` backend, when the cluster stops serving the `HTTPRoute`
kind after startup, the controller SHALL report `TrafficRouted=False` with
reason `CRDsMissing` on a `split` Experiment, rather than a generic API error.
Backend selection remains the startup decision; this reason covers only the
runtime case where the kind disappears while the manager runs.

#### Scenario: HTTPRoute kind removed while running
- **WHEN** the `gateway` backend is active and the `HTTPRoute` kind is no
  longer served when a `split` Experiment reconciles
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `CRDsMissing`

### Requirement: Experiment status records the resolved traffic backend

The controller SHALL record the backend in effect for an Experiment in
`status.traffic.backend` (`nginx` or `gateway`). Under the `gateway` backend in
`split` mode, when a production route is matched for the host, the controller
SHALL also record that route in `status.traffic.route` as its `name` and the
`parentRef` it examined, written as `namespace/name` taken from the route's own
`parentRefs`. The `nginx` backend SHALL omit `status.traffic.route`.

#### Scenario: Gateway backend records the examined route and parent
- **WHEN** a `split` Experiment under the `gateway` backend matches a production
  route whose parent is `prod-ns/shared-gw`
- **THEN** `status.traffic.backend` is `gateway`
- **AND** `status.traffic.route.name` is that route's name
- **AND** `status.traffic.route.parentRef` is `prod-ns/shared-gw`

#### Scenario: Nginx backend records only the backend
- **WHEN** a `split` Experiment runs under the `nginx` backend
- **THEN** `status.traffic.backend` is `nginx`
- **AND** `status.traffic.route` is absent

### Requirement: Controller emits an Event when traffic routing status changes

The controller SHALL emit a Kubernetes Event on an Experiment when its
`TrafficRouted` condition transitions — when the condition status or its reason
changes, including the first time it becomes `False`. The controller SHALL NOT
emit an Event on a reconcile that recomputes the same status and reason.

#### Scenario: Event on transition to a failure reason
- **WHEN** an Experiment's `TrafficRouted` condition changes from `True` to
  `False` with reason `ParentNotAccepted`
- **THEN** the controller emits one Event naming the new reason

#### Scenario: No Event when status is unchanged
- **WHEN** a reconcile recomputes `TrafficRouted` with the same status and
  reason as the stored condition
- **THEN** the controller emits no Event for that condition

### Requirement: Gateway backend reports a skipped restore

When another writer's change keeps the controller from putting back the recorded
weights of a rule, or from keeping the splits of other experiments on the route, it
MUST set the condition `RestoreSkipped` of the experiment to True with reason
`RouteChanged`. The message MUST name the route and what was left. The controller
MUST also emit a warning Event, and the cleanup SHALL still succeed.

#### Scenario: The other split does not fit the changed route
- **WHEN** two experiments split a route, another writer gives a rule backend
  weights above the limit, and one of the experiments is disabled
- **THEN** that experiment is `Disabled` with `RestoreSkipped=True`, and the message
  names the route and the other experiment
- **AND** the route keeps the weights of the other writer

#### Scenario: Backend added while the experiment runs
- **WHEN** another writer adds a backend to a weighted rule of a running experiment
- **THEN** the experiment has `RestoreSkipped=True`, and the message says that the
  rule did not get its original weights back

### Requirement: The RestoreSkipped condition lasts until the experiment restarts

The condition SHALL be absent when nothing was skipped, SHALL NOT affect `Ready`, and
SHALL stay until the experiment is started again.

#### Scenario: Experiment is started again
- **WHEN** a disabled experiment with `RestoreSkipped=True` is enabled
- **THEN** it has no `RestoreSkipped` condition

#### Scenario: Complete restore
- **WHEN** an experiment is disabled and the route gets back what it had
- **THEN** the experiment has no `RestoreSkipped` condition

#### Scenario: Status write conflicts
- **WHEN** the status write of the pass that skipped a restore meets a conflict
- **THEN** the condition is on the stored experiment all the same

### Requirement: Rules added for one experiment are merged

When the gateway backend adds rules to a route that select requests by a name,
`match` or bucket, it SHALL use one rule for all production rules whose filters,
timeouts and other settings are equal, as far as the Gateway API limit on matches
per rule allows. The merge SHALL NOT change which side serves a request.

#### Scenario: Route with several production rules
- **WHEN** a route has five production rules with equal settings and different
  paths and backends, and three Experiments each use `splitBy: user` and
  `selectByHeader: true`
- **THEN** all three are routed, and the route has at most 16 rules

#### Scenario: Production rules with different filters
- **WHEN** one of the production rules rewrites the path and the others do not
- **THEN** requests to the experiment on that rule's path are rewritten, and
  requests on the other paths are not

### Requirement: Gateway route limits are reported

When the rules for names, `match` and buckets would exceed what Gateway API allows
in one `HTTPRoute`, the controller SHALL NOT change the route, and SHALL report
`TrafficRouted=False` with the number of rules needed and the number allowed.

#### Scenario: Too many rules
- **WHEN** an Experiment would bring a route to more than 16 rules
- **THEN** it reports the limit in its `TrafficRouted` condition
- **AND** the experiments that are routed already keep their routing
