# Spec Delta

## MODIFIED Requirements

### Requirement: Gateway backend finds exactly one production route

The controller SHALL use the `HTTPRoute` in the experiment's namespace whose
`spec.hostnames` contains the experiment's `host`. If there is no such route,
the controller SHALL report `TrafficRouted=False` with reason `NoMatchingRoute`
naming the host, and SHALL NOT change any route. If more than one route lists
the host, the controller SHALL report `TrafficRouted=False` with reason
`TrafficConfigError` naming both routes, and SHALL NOT change any route.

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

## ADDED Requirements

### Requirement: Gateway backend requires an accepting parent

Under the `gateway` backend, after weighting the matched `HTTPRoute`, the
controller SHALL treat the route as usable only when at least one of its
`status.parents[]` entries has an `Accepted` condition of `True`. Otherwise the
controller SHALL report `TrafficRouted=False` with reason `ParentNotAccepted`,
naming the examined parent, rather than `TrafficRouted=True`.

#### Scenario: Parent has not accepted the route
- **WHEN** a `split` Experiment's host matches one `HTTPRoute`, and no entry in
  that route's `status.parents[]` has `Accepted=True`
- **THEN** the Experiment reports `TrafficRouted=False` with reason
  `ParentNotAccepted` and a message naming the parent
- **AND** the experiment's weights remain on the route

#### Scenario: Traffic becomes ready when the parent accepts
- **WHEN** a route that previously reported `ParentNotAccepted` gains a
  `status.parents[]` entry with `Accepted=True`
- **THEN** the controller re-reconciles and the Experiment reports
  `TrafficRouted=True` with reason `TrafficReady`
- **AND** no change to the experiment file is required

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
