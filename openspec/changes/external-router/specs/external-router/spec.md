# Spec Delta

## Purpose

Lets a proxy that Expo does not configure divide a host's traffic between production
and an experiment, while Expo still runs the experiment, limits its share and ends it.

## ADDED Requirements

### Requirement: An external router replaces the cluster's backend for one experiment

For a `split` Experiment with `router: external`, the controller SHALL create the
experiment Service and SHALL NOT write any routing: no canary Ingress, no splitter,
and no change to an `HTTPRoute`. Other Experiments keep the backend of the cluster.

#### Scenario: External experiment on the nginx backend
- **WHEN** a `split` Experiment with `router: external` has a ready pod
- **THEN** its Service `<name>-svc` exists and selects its pods
- **AND** no canary Ingress exists for it

#### Scenario: No production Ingress serves the host
- **WHEN** the backend is `nginx` and no Ingress serves the Experiment's host
- **THEN** the Experiment is not reported as `NoMatchingIngress`

#### Scenario: Two hosts, two routers
- **WHEN** one Experiment sets `router: external` and another, on a different host,
  does not
- **THEN** the second is routed by the backend of the cluster

### Requirement: The experiment Service publishes the share

The controller SHALL publish on the Service of an external Experiment the label
`expo.aleynikov.org/router: external`, and the annotations `expo.aleynikov.org/host`
with the host and `expo.aleynikov.org/traffic-percent` with the share, a whole number
from 0 to 100.

#### Scenario: Share is published
- **WHEN** an external Experiment for `api.example.com` with `trafficPercent: 10` has a
  ready pod
- **THEN** its Service has the label, the host `api.example.com` and the share `10`

#### Scenario: Live change
- **WHEN** the user runs `expo set-traffic` with `--percent 15` on that Experiment
- **THEN** the published share becomes `15`, and the pods are not restarted

#### Scenario: Someone edits the share on the Service
- **WHEN** another writer changes the annotation `expo.aleynikov.org/traffic-percent`
- **THEN** the controller sets it back

### Requirement: The published share is 0 unless the experiment may serve

The controller SHALL publish a share of 0 while no pod of the Experiment is ready,
while its spec is invalid, while it is over the budget of its host, and from the
moment that it is stopped or deleted.

#### Scenario: Pods are not ready yet
- **WHEN** an external Experiment is created and none of its pods is ready
- **THEN** the published share is `0`
- **AND** `TrafficRouted` is `False` with reason `WorkloadNotReady`

#### Scenario: Every pod stops being ready
- **WHEN** the last ready pod of a serving external Experiment becomes unready
- **THEN** the published share becomes `0`, and returns to its value once a pod is ready

#### Scenario: Over the budget
- **WHEN** the shares on the host would exceed its budget
- **THEN** the published share is `0` and the reason is `HostBudgetExceeded`

### Requirement: An external router falls back to production

The documentation SHALL state what a router must do: send to an experiment Service
only when it carries the label and a valid share above 0, and send every other
request to production, also when the Service is gone. A router that cannot read the
Services MAY use what it read last, for less than the drain time.

#### Scenario: Example router and a removed Service
- **WHEN** the documented example router runs and the experiment Service is deleted
- **THEN** every request is answered by production

#### Scenario: Example router and an invalid share
- **WHEN** the example router reads a share that is not a whole number from 0 to 100
- **THEN** it sends the experiment nothing

#### Scenario: Example router and an outage of the Kubernetes API
- **WHEN** the example router cannot read the Services for as long as the drain time
- **THEN** every request is answered by production

### Requirement: The budget limits the published share

The budget of a host SHALL apply to external Experiments, by the shares that they
publish. The operator's annotation on a production Ingress or `HTTPRoute` for that
host SHALL count as for other Experiments. Without such an object the default budget
of the cluster applies.

#### Scenario: Two external experiments share a host
- **WHEN** two external Experiments on one host ask for 5 and 10, with a budget of 20
- **THEN** each Service publishes its own share

#### Scenario: Single experiment over the default budget
- **WHEN** an external Experiment asks for 50 on a host that has no production Ingress
  or `HTTPRoute`, and the default budget is 20
- **THEN** it is refused with reason `HostBudgetExceeded`

### Requirement: One host has one kind of router

Experiments with a `trafficPercent` above 0 on one host SHALL NOT mix
`router: external` with the backend of the cluster. The controller SHALL refuse the
newer one with `TrafficRouted=False` and reason `RouterConflict`, and the message
SHALL name the other Experiment.

#### Scenario: External experiment joins a host that the backend splits
- **WHEN** an external Experiment starts on a host where an older Experiment is routed
  by the backend
- **THEN** the external one is `Failed` with reason `RouterConflict`
- **AND** the routing of the older one does not change

#### Scenario: The conflict ends
- **WHEN** the older Experiment is disabled
- **THEN** the external one publishes its share, with no change to its spec

### Requirement: Status says that the routing is delegated

When an external Experiment publishes its share, the controller SHALL set
`TrafficRouted=True` with reason `Delegated`. The message SHALL give the share and the
Service, and say that Expo does not see whether the router applies it. The value of
`status.trafficServing` SHALL be the published share.

#### Scenario: Serving external experiment
- **WHEN** an external Experiment publishes a share of 10
- **THEN** `TrafficRouted` is `True` with reason `Delegated`
- **AND** `status.trafficServing` is `10%`, and `Ready` can become `True`

### Requirement: Pods stay until the router had time to leave

When the share of an external Experiment falls from above 0 to 0, the controller SHALL
record the time in the Service annotation `expo.aleynikov.org/withdrawn-at`. It SHALL
NOT delete the pods or the Service, or replace the workload, before the drain time has
passed since then.

#### Scenario: Experiment is disabled
- **WHEN** a serving external Experiment is disabled, expires or its branch is merged
- **THEN** the published share is `0` at once and the phase is `Disabled`
- **AND** its pods keep running for the drain time, and are then deleted

#### Scenario: Experiment is deleted
- **WHEN** a serving external Experiment is deleted
- **THEN** the Experiment, its pods and its Service exist until the drain time has passed

#### Scenario: Experiment that never served
- **WHEN** an external Experiment that never published a share above 0 is disabled
- **THEN** its pods are deleted without a wait

#### Scenario: Controller restarts during the wait
- **WHEN** the controller restarts while an Experiment drains
- **THEN** the wait ends at the same time as without the restart

#### Scenario: Enabled again during the wait
- **WHEN** the Experiment is enabled again before the drain time has passed
- **THEN** its share is published again, and its pods are not replaced

### Requirement: The operator sets the drain time

The manager SHALL accept the flag `--external-router-drain`, a duration of 0 or more,
30 seconds when unset. It SHALL refuse to start with a negative value.

#### Scenario: Slow router
- **WHEN** the manager runs with `--external-router-drain=2m` and a serving external
  Experiment is disabled
- **THEN** its pods are deleted no earlier than two minutes after the share became 0

#### Scenario: Negative value
- **WHEN** the manager is started with `--external-router-drain=-1s`
- **THEN** it exits with an error that names the flag

### Requirement: Changing the router moves the experiment

When `router` changes on a running Experiment, the controller SHALL remove the former
routing before the new one takes effect, and SHALL keep the pods. An Experiment that is
no longer external SHALL NOT keep the label or the annotations on its Service.

#### Scenario: From the backend to an external router
- **WHEN** `router: external` is set on an Experiment that the backend routes
- **THEN** its canary Ingress is deleted or the production route is restored
- **AND** then the share is published

#### Scenario: From an external router to the backend
- **WHEN** `router` is removed from a serving external Experiment
- **THEN** its Service has no label or annotation of this contract
- **AND** the backend of the cluster routes it, and its pods are not restarted
