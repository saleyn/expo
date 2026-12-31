# Design

## Context

See proposal.md for the motivation. What shapes the approach:

- `TrafficRouter` has two operations, `ReconcileSplit` and `CleanupSplit`, and
  `trafficRouter()` returns one router for the whole manager. It is called in 13
  places, one of them for an Experiment that is already gone.
- `CleanupSplit` either succeeds or fails. No caller can wait, and pods are
  deleted directly after it.
- The experiment Service is applied as a whole, with server-side apply, before
  the router runs. Fields left out of an apply are removed.
- Host sharing and the budget work from Experiments and their status, not from
  routing objects, so they can count an external experiment as it is.
- The controller owns the Service and watches it, so a foreign edit starts a
  pass.

## Goals / Non-Goals

**Goals:**

- Unchanged behavior for every experiment that does not set `router`.
- A contract that a proxy can use with read access to Services and
  EndpointSlices only.
- No failed requests at the end of an experiment, for a router that reacts
  within the drain time.

**Non-Goals:**

- Measuring what the router does with the share.
- A router shipped or supported by Expo. The documented one is an example.
- A Service that mixes production and experiment pods.
- Telling the router which Service is production. Expo does not know it, and the
  router serves that host already.

## Decisions

**A field `router`, not a traffic mode or a third backend.** `traffic` says
whether users reach the experiment, and `router` says who sends them. A mode
`shared` would clash with "shared host". `traffic: none` promises that no user
gets there. A cluster backend `external` would force every host of the cluster
onto such a proxy.

**Two Services, not a mixed pool.** In one pool the share follows from the
number of pods and not from `trafficPercent`, scaling moves users between
versions, and other callers of the production Service would reach the
experiment.

**Label and annotations on the Service, not a read of the Experiment.** The
router has to watch the Service and its endpoints anyway. It then needs no
access to the CRD, and does not depend on its version. A ConfigMap per host was
considered: it would give one place to read, but several experiments would write
to one object. Names:

| Key | Kind | Value |
|---|---|---|
| `expo.aleynikov.org/router` | label | `external`, to select on |
| `expo.aleynikov.org/host` | annotation | the host |
| `expo.aleynikov.org/traffic-percent` | annotation | 0 to 100 |
| `expo.aleynikov.org/withdrawn-at` | annotation | RFC 3339 time, for Expo itself |

Later releases may add keys, but do not change the meaning of these.

**The router is chosen per experiment.** `trafficRouter()` becomes a function of
the Experiment. Cleanup removes the routing of both the external and the cluster
router, since the spec may have changed since the routing was written, and does
not know what it was. Both do nothing when nothing is left. An Experiment that
is gone has no Service to withdraw, as owner references remove it, so only the
cluster router runs there.

**The Service is written once per pass, with the share in it.** The share is
computed before the apply, from readiness and the budget. Two writes would
publish a wrong share in between, and would defeat the check that skips an
unchanged apply.

**`withdrawn-at` is on the Service.** It survives a restart, and it goes with
the object that it describes. It is set when the share falls to 0 and dropped
when it rises. An experiment without it never served, so its cleanup does not
wait. One that was withdrawn long ago has waited already.

**Cleanup returns a wait, not an error.** An error would be logged and retried
with growing delays. A typed result carries the remaining time, and the callers
that delete pods (disable, deletion, no longer targeted, change of workload
type) requeue after it. Callers that keep the pods (invalid spec, over the
budget, `traffic: none`) do not wait. The phase is `Disabled` from the start of
the wait, as it is stored before cleanup now.

**A mixed host is refused**, in the way `SplitByConflict` works. The backend's
weight and the external router's share would apply one after the other, so
neither share would be right. The nginx splitter and the gateway weights also
have to leave external experiments out when they collect the members of a host.

**Fields are rejected through the existing table.** `BackendSpecificFields` gets
`spec.match` for `nginx` and `gateway`, and an external experiment is checked as
the backend `external`. Lint without a known backend must compare with the
cluster backends only; otherwise it would start to warn about every `match`.

**The budget is looked up as today**, through the backend of the cluster. The
nginx lookup takes any production Ingress for the host, whatever its class, so a
custom nginx ingress can carry the annotation. A host with neither an Ingress
nor an `HTTPRoute` keeps the default of the cluster, at most 50.

## Risks / Trade-offs

- [The router ignores the share] → Expo cannot see it. The reason is `Delegated`
  and the message says so; the how-to recommends an alert on the router's own
  metrics.
- [The router is slower than the drain time] → The flag can be raised, and the
  how-to gives the rule: longer than the router's refresh interval plus its
  longest request.
- [Deletion in the foreground skips the wait] → Kubernetes then deletes the
  owned pods while the finalizer still holds the Experiment, as task 1.2 showed.
  Argo CD prunes this way by default. The how-to says to disable first, or to use
  background propagation.
- [The names are hard to change after a release] → Few keys, and one of them
  internal.
- [Two experiments briefly overlap while one drains] → A draining experiment
  publishes 0 and does not hold budget, so a router that lags can exceed the
  budget for that time.

## Prototype Results

Tasks 1.1 and 1.2 ran on k3d with OpenResty 1.27.1.2 and Services that were marked by
hand.

- With a share of 10, 1,000 user IDs gave the experiment 9.3%, and 1,000 plain numbers
  9.1%. With 30 it was 29.4%, and every ID that had the experiment at 10 kept it.
- A repeated run and the second replica gave the same side for every ID.
- With a poll every 2 seconds, both replicas followed a change in 1 to 2 seconds. An
  invalid share gave production everything.
- Read access to Services in one namespace is enough. EndpointSlices are not needed
  when the proxy uses the address of the Service.
- When the API refused the list, production got everything after 20 seconds, the
  maximum age of the list, which is below the default drain time.
- A Service that is deleted without a drain leaves an address that does not answer
  until the next poll. The example therefore sends a request to production when no
  connection was made within a second. One that reached the experiment is not sent
  again, because a POST may have had its effect.
- An owner with a finalizer that is deleted in the background kept its Deployment
  until the finalizer was removed. In the foreground the Deployment was deleted at
  once, with the finalizer still in place.

## Migration Plan

The field is optional, and the CRD gets it before the manager uses it. Before a
rollback to a release without the field, disable external experiments: the older
manager ignores `router` and would route them with the backend of the cluster.
