# Design

## Context

See proposal.md — Why. The relevant current-state facts that shape the approach:

- Backend selection is resolved once at startup (`ResolveTrafficBackend`,
  `internal/controller/backend.go`) into a manager-level string, and the
  `HTTPRoute` watch is wired only under the gateway backend
  (`SetupWithManager`, `experiment_controller.go`). The watch set cannot change
  without rebuilding the manager.
- The gateway router already fetches the matched `HTTPRoute`
  (`gatewayRouter.ReconcileSplit`, `gateway_router.go`) but inspects only
  `spec.hostnames`, never `status.parents[]`.
- Split-mode failures surface through a single flat error type,
  `trafficConfigError{msg string}` (`traffic_router.go`), which the reconciler
  maps to exactly one reason, `TrafficConfigError`, at the `setCondition(...,
  ConditionTrafficRouted, ...)` call site; everything else becomes
  `TrafficError`.
- `status` has no structured backend/route fields; the backend appears only as
  free text appended to the `TrafficRouted` message (`"(backend: gateway)"`).
- The metrics exporter emits one `expo_experiment_condition` series per
  condition type (`metrics.go`); it carries `type` and `status` but not the
  reason, so new reasons add no metric cardinality.

## Goals / Non-Goals

**Goals:**
- Make the parent-route situation and the resolved backend readable from
  `kubectl describe experiment`, without new RBAC on Gateway API objects or a new
  watch. Emitting Events does need `create` and `patch` on `events.k8s.io`
  events.
- Distinguish "no route for host" from "route rejected by its parent" from
  "kind missing at runtime" as condition reasons.
- Close the silent case where `TrafficRouted=True` fires while the parent
  rejects the route.

**Non-Goals:**
- Changing which backend is selected, or selecting it dynamically at runtime.
- Reading `ResolvedRefs` or `Programmed` parent conditions — only `Accepted`.
- Adding any `ExperimentSpec` field or changing the experiment file format.

## Decisions

### One condition with a reason taxonomy, not a second condition

`TrafficRouted` is defined as outcome-oriented ("traffic reaches the experiment
as specified"), and its `False` is subdivided by reason. **Alternative
considered:** a second `TrafficBackendReady` condition. Rejected because (a) the
`Ready` rollup (`isExperimentReady`) already gates on `TrafficRouted`, so a
second condition would need wiring in and would sit in lockstep with it; (b)
the metrics exporter would emit a permanent extra series per experiment; (c)
expo's conditions are a positive-polarity progression (SpecValid →
ResourcesCreated → TrafficRouted → Ready), not orthogonal Gateway-API-style
conditions. Under an outcome definition, `ParentNotAccepted → False` is honest,
not a conflation, so one condition suffices. The structured facts
(`backend`, `route`) live in `status.traffic`, not in the condition message.

### Read acceptance from the HTTPRoute's own status

`ParentNotAccepted` is decided from the matched route's
`status.parents[].conditions` (`type: Accepted`), which the Gateway controller
writes. **Alternative considered:** fetch the parent Gateway (and GatewayClass)
and read its listener/attachment status. Rejected because it needs new RBAC on
Gateway/GatewayClass and a new watch to re-evaluate. Reading the route's own
status needs neither: the controller already fetches the route, and the
existing `HTTPRoute` watch already re-triggers a reconcile when the Gateway
controller updates that status — so recovery to `TrafficReady` is automatic.

### Backend selection stays startup-locked; only parent-usability is per-reconcile

`auto` does not hot-swap backends when CRDs appear later. **Rationale:**
switching backend changes the watch set, which controller-runtime builds at
manager construction; a running manager cannot cleanly add the `HTTPRoute`
watch. Parent-usability, by contrast, is a per-reconcile read of an
already-watched object. `CRDsMissing` is therefore a rare runtime race (kind
removed while running), not a backend-reselection trigger; explicit
`--traffic-backend=gateway` still hard-exits at startup when the kind is absent.

### Carry the reason on the existing error type

`trafficConfigError` gains a `reason` field defaulting to `TrafficConfigError`;
`configErrorf` keeps that default so existing call sites are unchanged. The
no-route case (`matches == 0`) is tagged `NoMatchingRoute`; the new
parent-acceptance check returns `ParentNotAccepted` carrying the parent
identity; the "several routes" case keeps `TrafficConfigError`. The reconciler
reads `err`'s reason via `errors.AsType`, which still unwraps through the
`fmt.Errorf("%w")` wrapping at the two call sites. **Alternative considered:**
distinct error types per reason — more types for no gain, since one field with
an accessor covers it.

### Write weights before checking acceptance

The gateway router applies its weights first, then checks `Accepted`. If not
accepted it reports `ParentNotAccepted` but leaves the weights in place, so
routing takes effect the moment the parent accepts (and the route-status update
re-triggers reconcile). **Alternative considered:** gate the write on
acceptance. Rejected: it creates a chicken-and-egg stall and adds no safety —
unaccepted weights route nothing.

### Confirm a missing kind with a live read

Removing the CRD deletes its routes, which empties the manager's cache without
failing the cached List. When no route matches, the router therefore lists once
through the API reader: a 404 or a missing mapping is `CRDsMissing`, and success
is `NoMatchingRoute`.

### Pod health follows the rollout, not only the ready count

`readyReplicas` counts pods of every revision. During a failed rollout the old
pods stay ready, so the count alone would report a crashing image as `Ready`.
Pod health therefore uses the rule of `kubectl rollout status`: the workload
controller has observed the current generation, every pod is of the current
revision, and the desired number are ready. **Alternative considered:** the
Deployment's `Available` condition. Rejected: it also counts old pods, and
StatefulSets do not have it.

The workload is read from the cache, and `Owns` already triggers a pass on each
workload status change, so no new watch, RBAC or polling is needed. A workload
that is not in the cache yet is not healthy; its creation event triggers the
next pass.

Pod health gates `Ready` only. `phase` stays `Running` and `TrafficRouted` keeps
its meaning, so a rollout does not look like a routing or reconcile failure. The
separate reason `PodsNotReady` tells it apart from a failed prerequisite.

### Ready is lowered in one place

`Reconcile` checks the prerequisites after every pass of an enabled experiment,
which covers each way a pass can stop early. `Ready` is raised only at the end of
a complete pass. A disabled experiment keeps the conditions of its last enabled
pass.

### An unchanged pass writes no status

`ResourcesCreated` is `False` for part of every pass, which gave it a new
`lastTransitionTime` and so a status write each time. Before the status is
compared and stored, a condition whose status matches the stored one gets its
old transition time back. This follows the Kubernetes condition convention and
removes needless writes that raced with other writers.

### Events only on transition

The reconciler gains an `EventRecorder` and emits on `TrafficRouted`
transitions (status or reason change). It compares the condition with the one
stored before the pass, and emits after the status write succeeds
(`persistStatus`), so a pass retried on a conflict does not emit twice. It uses
`GetEventRecorder` (`events.k8s.io`), since controller-runtime deprecates
`GetEventRecorderFor`. A per-reconcile emit
would flood, since the loop runs on every route edit and resync.

## Risks / Trade-offs

- [A route's `status.parents[]` is slow to populate, so a freshly valid route
  briefly reads `ParentNotAccepted`] → self-correcting: the route-status update
  re-triggers reconcile and flips to `TrafficReady`; the reason/message make
  the transient state legible rather than silent.
- [`parentRef` can name a cross-namespace Gateway via `ReferenceGrant`] →
  parentRef is taken from the route's actual `parentRefs` entry as
  `namespace/name`, not assumed same-namespace, so cross-namespace parents are
  labeled correctly.
- [The `Accepted` condition is necessary but not sufficient for traffic to
  flow — `ResolvedRefs`/`Programmed` can still be false] → acknowledged and out
  of scope; `Accepted` covers the motivating "no usable parent" case, and the
  taxonomy can be extended later without changing this design.
- [CRD regeneration drift between the Go types and the manifest] → the status
  additions are generated (`make manifests generate`); a task verifies the
  committed CRD matches.

- [`Ready` is `False` during every rollout, and until pods first run] → intended;
  `PodsNotReady` and the message separate it from a failure. Alerts on `Ready`
  need a delay longer than a normal rollout.

## Migration Plan

Status-only, additive. New `status.traffic` fields are optional and absent on
existing resources until the next reconcile populates them; no stored-object
migration. Rollback is a controller image revert — the extra status fields are
ignored by an older controller and harmless on the CRD. No webhook or
experiment-file change, so no author-facing migration.
