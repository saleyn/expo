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
canary annotations, as the controller does today. `trafficPercent` SHALL set the
canary weight, and `match` SHALL set the canary header/cookie annotations.

#### Scenario: Canary Ingress is created on the nginx backend
- **WHEN** a `split` Experiment with `host: api.example.com` is reconciled under
  the `nginx` backend
- **THEN** a canary Ingress for that host is created with the weight and match
  annotations
- **AND** no Gateway API object is created

### Requirement: `gateway` backend realizes split on the production HTTPRoute

When the active backend is `gateway`, the controller SHALL realize `split` mode
by adding the experiment Service as a weighted backend to every rule of the
existing `HTTPRoute` for the experiment's `host`, at `trafficPercent` percent of
each rule, and SHALL NOT create a separate route. `match` SHALL add rules to
that route sending matching requests to the experiment Service.

#### Scenario: Production route is weighted on the gateway backend
- **WHEN** a `split` Experiment with `host: api.example.com` and
  `trafficPercent: 10` is reconciled under the `gateway` backend, and one
  `HTTPRoute` in its namespace lists `api.example.com` in `spec.hostnames`
- **THEN** each rule of that route weights the experiment Service to 10% and its
  production backends to 90% in total
- **AND** no other `HTTPRoute` and no canary Ingress is created

#### Scenario: trafficPercent change re-weights the route
- **WHEN** the Experiment's `trafficPercent` changes from 10 to 25
- **THEN** the route's rules weight the experiment Service to 25%

#### Scenario: Header match sends matching requests to the experiment
- **WHEN** the Experiment sets `match.header` `{name: X-Canary, value: "true"}`
- **THEN** requests to the host with `X-Canary: true` reach the experiment
  Service on every path the route serves
- **AND** other requests follow the weights

### Requirement: Gateway backend finds exactly one production route

The controller SHALL use the `HTTPRoute` in the experiment's namespace whose
`spec.hostnames` contains the experiment's `host`. If there is no such route, or
more than one, the controller SHALL report a configuration error on the
Experiment status naming the host, and SHALL NOT change any route.

#### Scenario: No route serves the host
- **WHEN** the `gateway` backend is active and no `HTTPRoute` in the namespace
  lists the experiment's host
- **THEN** the Experiment reports `TrafficRouted=False` with a message naming the
  host
- **AND** no route is modified

#### Scenario: Several routes serve the host
- **WHEN** two `HTTPRoute`s in the namespace list the experiment's host
- **THEN** the Experiment reports `TrafficRouted=False` naming both routes
- **AND** neither route is modified

### Requirement: Gateway backend restores the production route

When a `split` Experiment under the `gateway` backend is disabled, expires, is
deleted, or leaves `split` mode, the controller SHALL remove the experiment's
backends and rules from the production route and restore the weights it changed,
leaving the route as it was before the experiment. A rule that another writer
changed in the meantime SHALL be left as that writer left it.

#### Scenario: Route is restored on disable
- **WHEN** a `split` Experiment that weighted a production route is disabled
- **THEN** the route has no backend or rule that refers to the experiment
  Service
- **AND** each rule's production weights equal their values before the
  experiment

#### Scenario: Restoration is idempotent
- **WHEN** cleanup runs again after the route was already restored, or after the
  route was deleted
- **THEN** it succeeds without changing anything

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
