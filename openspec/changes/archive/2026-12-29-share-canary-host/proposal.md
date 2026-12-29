# Proposal

## Why

Today one host can carry only one `split` Experiment: the controller rejects a
second one on the same host (`traffic-routing`, "Two experiments cannot share a
host"). The nginx backend cannot work around this either. ingress-nginx accepts
several canary Ingresses for one host, but it sends canary traffic only to the
first alternative backend, so the others receive nothing. Teams that want to try
several variants on one host, each with a small share of traffic, cannot do so.

## What Changes

- Several `split` Experiments in the same namespace MAY share one host. Each
  receives its own `trafficPercent` share of that host's traffic.
- A per-host budget caps the total share: the sum of `trafficPercent` across the
  split Experiments on one host SHALL NOT exceed 20, unless the operator allows
  another limit for that application on its production Ingress or `HTTPRoute`.
  This also limits an Experiment that is alone on its host. A manager flag sets
  the default of a cluster, up to 50. The check runs when an Experiment starts
  routing, so a limit changed after creation still applies. An Experiment that
  would exceed the budget is refused with a condition reason and does not start
  routing.
- **BREAKING**: the requirement that a host carries at most one `split`
  Experiment is replaced by the shared-host requirement above.
- nginx backend: the controller routes all split traffic for a host through one
  per-host splitter Service, which the canary Ingress targets. The splitter
  divides traffic among the host's experiments by their weights.
- gateway backend: each split Experiment adds its own weighted backend to the
  host's `HTTPRoute`, and the budget applies to the sum of those weights.
- Not in this change: the Grafana Gantt filters (max rows, Experiment name) and
  its fixed-height rows. These are dashboard behaviour, not controller behaviour,
  so they are documented in the dashboard and `docs/` rather than the spec.
- Not in this change: `expo_experiment_created_timestamp_seconds`. It is already
  implemented and recorded as a requirement in the main `observability` spec.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `traffic-routing`: replaces the one-split-experiment-per-host requirement with
  shared hosts and a per-host budget, 20% by default, that the operator can change
  per application.
- `traffic-backend`: the `nginx` backend routes a shared host through a per-host
  splitter, and the `gateway` backend weights several experiments on one route.
- `experiment-controller-core`: replaces the single canary per host with the budget
  refusal, and updates the error and condition scenarios that named the conflict.
- `experiment-crd`, `observability`: update the wording on `host` and on the refused
  Experiment.

## Impact

- `internal/controller/experiment_controller.go`: `checkCanaryConflict` becomes a
  budget check; the reconcile path reports the refusal as a condition.
- Traffic backends: a per-host splitter (Deployment, Service, and configuration)
  for the nginx backend; additional weighted backends on the HTTPRoute for the
  gateway backend.
- Manager flag `--default-host-traffic-percent` and the chart value
  `manager.defaultHostTrafficPercent`.
- Status and events: a new condition reason for a budget refusal.
- One Experiment alone on a host is routed as before, but one with a higher
  `trafficPercent` than the budget is refused after the upgrade.
