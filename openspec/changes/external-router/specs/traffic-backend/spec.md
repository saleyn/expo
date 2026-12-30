# Spec Delta

## MODIFIED Requirements

### Requirement: Backend is selected by the operator, not the experiment

The controller SHALL read the active traffic backend from a manager-level
setting (`nginx`, `gateway`, or `auto`), not from any field of the Experiment.
The experiment file format SHALL be identical for every backend: no field of
`ExperimentSpec` names or implies a backend. An Experiment MAY opt out of the
active backend with `router: external`; it cannot choose another backend.

#### Scenario: Same experiment file runs on either backend
- **WHEN** an Experiment with `traffic: split`, `trafficPercent: 10`, `host:
  api.example.com` is applied to a cluster running the `nginx` backend, and the
  byte-identical file is applied to a cluster running the `gateway` backend
- **THEN** both clusters route ~10% of requests for that host to the experiment
- **AND** neither file contains any backend-specific field

#### Scenario: Operator sets the backend at install time
- **WHEN** the controller is started with the backend set to `gateway`
- **THEN** all `split` experiments in the cluster that do not set
  `router: external` are realized on Gateway API routes
- **AND** changing the setting does not require editing any Experiment

#### Scenario: Experiment names a backend
- **WHEN** a user applies an Experiment with `router: gateway`
- **THEN** the API server rejects it, because `external` is the only value

### Requirement: Experiment status records the resolved traffic backend

The controller SHALL record the backend in effect for an Experiment in
`status.traffic.backend` (`nginx` or `gateway`, or `external` for an Experiment in
`split` mode with `router: external`). Under the `gateway` backend in
`split` mode, when a production route is matched for the host, the controller
SHALL also record that route in `status.traffic.route` as its `name` and the
`parentRef` it examined, written as `namespace/name` taken from the route's own
`parentRefs`. The `nginx` backend and an external router SHALL omit
`status.traffic.route`.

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

#### Scenario: External router is recorded
- **WHEN** a `split` Experiment with `router: external` runs under the `gateway`
  backend
- **THEN** `status.traffic.backend` is `external`
- **AND** `status.traffic.route` is absent
