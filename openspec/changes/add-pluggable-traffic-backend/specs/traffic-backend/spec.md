# Spec Delta

## Purpose

Lets a cluster operator choose which data-plane realizes `split` mode traffic
weighting — ingress-nginx canary annotations or a Gateway API `HTTPRoute` — while
experiment authors write the same experiment file regardless of the choice.

## ADDED Requirements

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
- **THEN** all `split` experiments in the cluster are realized as Gateway API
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

### Requirement: `gateway` backend realizes split via weighted HTTPRoute

When the active backend is `gateway`, the controller SHALL realize `split` mode
by creating the experiment Service and an `HTTPRoute` that attaches to the
operator-configured parent `Gateway` and lists weighted `backendRefs` for the
experiment and production Services. `trafficPercent` SHALL set the experiment
backend weight relative to the production backend, and `match` SHALL set the
route's header/cookie matches.

#### Scenario: HTTPRoute is created on the gateway backend
- **WHEN** a `split` Experiment with `host: api.example.com` and
  `trafficPercent: 10` is reconciled under the `gateway` backend
- **THEN** an `HTTPRoute` for that host is created attached to the configured
  parent Gateway
- **AND** its backendRefs weight the experiment Service to ~10% and the
  production Service to ~90%
- **AND** no canary Ingress is created

#### Scenario: Gateway backend needs operator-supplied cluster facts
- **WHEN** the `gateway` backend is active but no parent Gateway or production
  backend is configured
- **THEN** the controller reports a clear configuration error on the Experiment
  status and does not create a partial route

### Requirement: `auto` selects a backend from the cluster

When the backend is `auto`, the controller SHALL use the `gateway` backend when
the Gateway API CRDs and a usable parent Gateway are present, and otherwise fall
back to the `nginx` backend. The resolved backend SHALL be observable.

#### Scenario: Auto resolves to gateway when available
- **WHEN** the backend is `auto` and the cluster has the Gateway API CRDs and a
  usable parent Gateway
- **THEN** `split` experiments are realized as `HTTPRoute`s

#### Scenario: Auto falls back to nginx
- **WHEN** the backend is `auto` and the Gateway API CRDs are absent
- **THEN** `split` experiments are realized as canary Ingresses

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
