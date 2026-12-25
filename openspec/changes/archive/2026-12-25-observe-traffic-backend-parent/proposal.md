# Proposal

## Why

Under the `gateway` traffic backend, the controller finds the production
`HTTPRoute` by host but never checks whether that route's parent Gateway has
accepted it. When the Gateway API CRDs exist but no usable parent Gateway is
configured — or the parent has not accepted the route — a `split` experiment
reports `TrafficRouted=True` the moment the weights are written, even though no
traffic can flow. An operator running `kubectl describe experiment` cannot tell
"no route serves this host" from "a route exists but its Gateway rejects it,"
cannot see which parent was examined, and cannot even see which backend is in
effect for that experiment without reading controller logs.

The aggregate `Ready` condition has the same weakness. It was computed only at
the end of a successful pass, so it stayed `True` after a prerequisite failed,
and it ignores pod health, although the main spec requires healthy replicas. An
experiment whose pods crash reports `Ready=True`.

## What Changes

- Add a structured `status.traffic` sub-object to the Experiment status
  subresource: the `backend` in effect for the experiment (`nginx` or
  `gateway`), and, under the gateway backend in `split` mode, the resolved
  `route` (its `name` and the `parentRef` — `namespace/name` — that was
  examined).
- Under the gateway backend, after the weights are applied, read parent
  acceptance from the matched `HTTPRoute`'s own `status.parents[]` (`Accepted`
  condition, written by the Gateway controller) and reflect it on the
  Experiment. This closes the current silent case where `TrafficRouted=True`
  fires while the parent rejects the route.
- Split the `TrafficRouted=False` signal into a reason taxonomy so the cause is
  readable without logs:
  - `NoMatchingRoute` — no `HTTPRoute` in the namespace lists the host
    (re-labels an error reported today as `TrafficConfigError`).
  - `ParentNotAccepted` — a route matches the host, but no entry in its
    `status.parents[]` has `Accepted=True`; the message names the parent. This
    is new detection, not a re-label.
  - `CRDsMissing` — the `HTTPRoute` kind is not served at reconcile time (a
    runtime race; explicit `--traffic-backend=gateway` still fails at startup).
  - The existing `TrafficReady`, `TrafficConfigError`, `CanaryConflict`, and
    `TrafficError` reasons are retained. "Several routes list the host" stays
    `TrafficConfigError`. `TrafficRouted` is defined as outcome-oriented
    ("traffic reaches the experiment as specified").
- Emit a Kubernetes Event when the `TrafficRouted` condition transitions
  (status or reason change), including the first time it goes `False`, rather
  than on every reconcile.
- The `nginx` backend sets `status.traffic.backend: nginx` and omits `route`
  (a canary Ingress has no parent-Gateway concept).
- Re-evaluate `Ready` on every pass of an enabled experiment, so it turns `False`
  when a prerequisite fails.
- Require healthy pods for `Ready`: the workload's rollout is complete and the
  desired number of pods are ready. Otherwise `Ready` is `False` with the new
  reason `PodsNotReady`.

Not breaking: the experiment file format is unchanged, no `ExperimentSpec`
field is added, and no status field is removed. This is a status-only,
operator-facing observability change. `Ready` becomes stricter: it now turns
`True` only once the pods run, and is `False` during a rollout, so automation
that waits for `Ready` waits longer.

## Capabilities

### New Capabilities

<!-- None. This change surfaces existing behavior; it introduces no new durable capability. -->

### Modified Capabilities

- `traffic-backend`: The gateway backend gains parent-route acceptance as an
  observed input — after applying weights it inspects the matched `HTTPRoute`'s
  `status.parents[]` `Accepted` condition, distinguishes `NoMatchingRoute` from
  `ParentNotAccepted` from `CRDsMissing`, records the resolved backend and the
  examined route/parent on the Experiment status, and emits an Event on
  `TrafficRouted` transitions. Backend selection remains startup-locked.
- `experiment-crd`: The status subresource gains a `traffic` object
  (`backend`, and `route` with `name` and `parentRef`) alongside the existing
  `phase`, `podsReady`, `trafficServing`, `conditions`, `observedGeneration`,
  and `message` fields.
- `experiment-controller-core`: `Ready` is re-evaluated on every pass, pod
  health is defined, and `PodsNotReady` names the case where only pods are
  missing.

## Impact

- `api/v1/experiment_types.go`: new `TrafficStatus` (and nested `RouteStatus`)
  types on `ExperimentStatus`; regenerated deepcopy and CRD manifest
  (`config/crd/bases/expo.aleynikov.org_experiments.yaml`).
- `internal/controller/traffic_router.go`: `trafficConfigError` gains a
  `reason` field (defaulting to `TrafficConfigError`) so a reason travels with
  the error through the existing `fmt.Errorf` wrapping and `errors.AsType`
  unwrap at the call sites.
- `internal/controller/gateway_router.go`: after weighting, read the matched
  route's `status.parents[]` `Accepted`; return the typed `NoMatchingRoute` /
  `ParentNotAccepted` reasons carrying the parent identity; surface the matched
  route name and parentRef for status.
- `internal/controller/experiment_controller.go`: set `status.traffic`; map the
  typed reasons at the existing `setCondition(..., ConditionTrafficRouted, ...)`
  call sites; emit Events on condition transitions (reconciler gains an
  `EventRecorder`).
- `config/rbac/role.yaml` and the Helm chart's manager role: `create` and `patch`
  on `events.k8s.io` events, which emitting Events needs.
- `dist/chart`: the CRD template gains the same `status.traffic` schema.
- `Ready` condition (`internal/controller/experiment_controller.go`): lowered after
  any pass that stops at a failed prerequisite, and gated on the health of the
  owned Deployment or StatefulSet, which is read from the existing cache.
- No new RBAC on Gateway API objects: acceptance is read from the
  already-fetched `HTTPRoute`, not from Gateway or GatewayClass objects. No new
  watch: the existing `HTTPRoute` watch
  (`SetupWithManager`) already re-triggers reconciles when the Gateway
  controller updates route status.
- Out of scope: hot-swapping backends at runtime; reading `ResolvedRefs` or
  `Programmed` conditions (only `Accepted` is used); any change to the
  experiment file format.
