# Design

## Context

See proposal.md - Why. Today `checkCanaryConflict` in
`internal/controller/experiment_controller.go` lists the same-namespace split
peers on a host (`hostPeers`) and rejects a second one; the older Experiment
holds the host. ingress-nginx merges several canary Ingresses for one host into
`alternative_backends`, but its balancer (`rootfs/etc/nginx/lua/balancer.lua`)
routes canary traffic only through `alternative_backends[1]` (a TODO notes that
traffic shaping for more than one backend is unsupported). The gateway backend
already rewrites one `HTTPRoute` per host, so it can hold several weighted
backends.

## Goals / Non-Goals

**Goals:**
- Several split Experiments on one host, each with its own share, under one
  shared budget per host, 20% by default.
- The budget is enforced when an Experiment starts routing, so later changes to
  the budget or to other Experiments are still checked.
- nginx and gateway both honour the same budget and the same weights.

**Non-Goals:**
- Cross-namespace sharing. The existing host-peer scope stays namespace-local.
- Sticky, per-user assignment beyond what `match` already provides.
- Grafana Gantt changes (dashboard work, not controller behaviour).

## Decisions

**D1. nginx: one per-host splitter Deployment behind a Service.** When two or
more split Experiments share a host, the controller creates a splitter
Deployment and Service named for the host. The canary Ingress for the host
targets this Service with the total canary weight (sum of the host's
`trafficPercent`). The splitter is an nginx pod whose configuration, rendered
from a ConfigMap, uses weighted `split_clients` to pick the experiment Service
per request in proportion to each `trafficPercent`. A single-Experiment host
keeps today's direct canary Ingress, so existing behaviour is unchanged.
*Alternatives:* (a) several canary Ingresses for one host: rejected, because
ingress-nginx sends canary traffic only to the first alternative backend; (b) a
service mesh: rejected, too large a dependency for this controller.

ingress-nginx's admission webhook also rejects a second canary Ingress for a
host, so the canary being replaced is always deleted before the new one is
written, in both directions.

While no splitter pod is ready, one member (one that already has traffic, else
the oldest) keeps a direct canary and the others wait with reason
`SplitterNotReady`. A waiting member still counts against the budget and stays
in the splitter's configuration; otherwise each pass would undo the other's
work.

A new split rolls the splitter's pods, and the old ones divide what they get among
the members they know. A higher total would give those members more than their
shares, so while old pods run the canary weight may fall but not rise, and a
joining member waits with `SplitterNotReady`.

The splitter objects have no owner reference, because several experiments share
them. Annotations record the host and its members, and a watch on the objects
reconciles those members. An experiment leaves by that record rather than by its
spec, which may already name another host.

One canary Ingress holds one header and cookie rule, so one member per host may
set `match`; a second is refused. The splitter re-checks the rule so matching
requests reach the right member.

**D2. gateway: several weighted backends on the existing HTTPRoute.** Each split
Experiment adds its own weighted backend to every rule of the host's
`HTTPRoute`. Weights are the Experiments' `trafficPercent`, and the production
backends keep the remainder. Changes are written with the same
`expo.aleynikov.org/split` annotation the controller already records, so
restoring the route on disable removes only that Experiment's backend.

The annotation keeps the original weights once and adds an entry per Experiment
(percentage, match, group). Each write restores the platform's rules from it and
applies all entries again in order of name, so weights always derive from the
original ones and the result does not depend on which Experiment is reconciled.
That matters because each write starts another pass through the route watch. An
entry whose Experiment no longer holds a share is dropped by any pass, so a new
Experiment never adds to one that has stopped. A record from an earlier release
has no entries; its own Experiment rewrites it, and others wait for that. After
a rollback, an earlier release cleans up only the first Experiment of a shared
route, so shared hosts should be reduced to one Experiment first.

**D3. Budget check at routing start, in the reconcile path.**
`checkCanaryConflict` becomes a budget check: it sums the `trafficPercent` of
the active split peers on the host and refuses the Experiment when the sum plus
its own share exceeds the budget (D6). The refusal sets `TrafficRouted=False`
with a dedicated reason, as the existing conflict does, and the Experiment does
not change routing. Checking at start, not only at creation, means a budget
lowered later, or peers that come and go, still hold.

**D4. The budget is per host and per namespace.** It uses the same peer set as
`hostPeers`, so the rule and its error messages stay consistent.

**D5. Single-writer invariant kept.** The check compares Experiment specs and
status, read live because the cache may lag the previous pass. It is safe only
with one reconcile worker (as documented on `SetupWithManager`). This change
does not raise that concurrency.

**D6. The operator raises the budget per application, on production's object.**
20% is a safety limit, so going over it takes an explicit act by the one who
runs the application. The annotation `expo.aleynikov.org/max-traffic-percent`
sits on the production Ingress or `HTTPRoute`, like `tag-role`. *Alternatives:*
a field on the Experiment: rejected, since its author would grant themselves the
exception; a manager flag alone: rejected, since it would lift the safety
measure for every application at once.

The flag `--default-host-traffic-percent` sets the default of a cluster, from 0
to 50; it is 20 when unset. At 50 production still gets at least half of the
traffic of every host, and more than that stays a decision per application. Its
name keeps it apart from `--max-traffic-percent`, which caps the
`trafficPercent` of a single Experiment.

## Risks / Trade-offs

- [The splitter adds a pod and config on the request path for shared hosts] →
  Health-check the splitter; fall back to the direct canary Ingress when no
  experiment is ready. Measure added latency in the verification task.
- [A budget refusal at start can leave an Experiment in a state the operator
  must notice] → A dedicated reason, plus an Event, so the refusal is visible in
  `kubectl describe` and in `expo_experiment_condition_reason`.
- [Gateway weights are rewritten on several Experiments at once] → One writer
  per host: the existing single reconcile worker serialises the rewrites.
- [Budget race between two Experiments starting together] → The single worker
  reconciles one Experiment at a time, so the second sees the first's routing.

## Migration Plan

No data migration. Existing single-Experiment hosts keep their routing, unless
the share is over the budget; annotate those hosts before the upgrade. Rollout
is a controller upgrade. Rollback: leave one split Experiment per host, so the
controller deletes its splitters and restores single-Experiment routing, then
roll the controller back.

## Open Questions

None block the spec or the task breakdown. The splitter's exact nginx image and
health-check path are chosen during implementation (tasks 1.1 and 2.1).
