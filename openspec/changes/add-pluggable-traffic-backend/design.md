# Design

## Context

See proposal.md - Why. `reconcileSplitMode` (`internal/controller/experiment_controller.go`) creates the experiment Service and then hands the weighted routing to a `TrafficRouter` (`internal/controller/traffic_router.go`). The only router today is `nginxRouter` (`internal/controller/canary.go`): a canary Ingress whose only backend is the experiment Service, which ingress-nginx merges with the pre-existing production Ingress for the same `host` and weights. Split cleanup calls `CleanupSplit` before deleting the Service. `checkCanaryConflict` enforces one experiment per host by comparing Experiment specs only. The manager (`cmd/main.go`) is configured purely by flags.

Gateway API has no equivalent of the canary merge. When two `HTTPRoute`s attached to the same Gateway have the same hostname, path and match, the older route wins every request (HTTPRoute matching precedence ends with "oldest creation timestamp"). A separate experiment route next to the production route would therefore receive nothing, and an experiment route that replaced production's would leave the host unrouted once deleted.

## Goals / Non-Goals

**Goals:**
- One `TrafficRouter` seam that both the `nginx` and `gateway` paths satisfy, so `reconcileSplitMode`, split cleanup, and conflict checks stay backend-agnostic.
- Backend chosen once at the manager level; the experiment file never names a backend.
- Default behavior identical to today (`nginx`), so the change is non-breaking and the `gateway` path is additive.
- Under `gateway`, an experiment shifts traffic on the production route that already serves its host, and leaves that route as it found it when the experiment ends.

**Non-Goals:**
- No new experiment-author field, and no percentage-within-match capability in this change (the webhook/lint guard only reserves the rule for later).
- No session affinity / consistent-hashing work; stickiness stays a documented non-feature.
- No change to `none` or `all` modes.
- Expo does not create, own or delete production `HTTPRoute`s, and does not attach to a Gateway itself.
- No cross-namespace routing: the production route must be in the experiment's namespace, so no `ReferenceGrant` is needed.

## Decisions

**1. A `TrafficRouter` interface, selected at startup.** (Implemented.)
`type TrafficRouter interface { Name() string; ReconcileSplit(ctx, exp) error; CleanupSplit(ctx, exp) error }`. The reconciler creates the experiment Service for every backend; a router owns only the routing. The reconciler holds one `Router` chosen in `main.go` from `--traffic-backend`; nil means `nginxRouter`. *Alternative considered:* per-Experiment backend field — rejected because it leaks a cluster fact into the author's file and breaks the "same file everywhere" goal.

**2. The `gateway` router edits the production route instead of creating one.** For an experiment with `host: H`, the router finds the one `HTTPRoute` in the experiment's namespace whose `spec.hostnames` contains `H` exactly. Zero or several matches is a configuration error reported on status, and nothing is changed. The route's parents, and the production backends in its rules, are whatever the operator already configured, so Expo needs no flag for the parent Gateway or the production Service. *Alternatives considered:* a separate experiment route (loses to the older production route, see Context); Expo taking over the host's route for the experiment's lifetime (production traffic depends on Expo, and cleanup leaves the host unrouted); naming the route on a manager flag (one route per manager cannot serve several apps).

**3. Weight mapping on every rule of the production route.** The nginx canary takes `trafficPercent` of all traffic for the host, across paths. To match, the router changes each rule of the production route: with `p = trafficPercent` and the rule's existing backend weights `w_i` (default 1) summing to `W`, each `w_i` becomes `w_i * (100 - p)` and a `backendRef` to the experiment Service (port 80) is added with weight `p * W`. Ratios between production backends are kept, the experiment receives exactly `p`% of each rule, and all weights stay integers. `p = 100` sets the production weights to 0; `p = 0` leaves the experiment ref at weight 0.

**4. Match rules become extra rules on the same route.** For `match.header`, the router adds, for each production rule, a copy of that rule's matches with the header match added, whose only backend is the experiment Service. The copy has one more header match than the rule it copies, so Gateway API precedence sends matching requests to the experiment while non-matching ones fall through to the weighted rule; copying the path keeps a longer production path from outranking it. `match.cookie` maps to a `Cookie` header match with a `RegularExpression` value equivalent to ingress-nginx's `<name>=always`. Regular-expression header matching is Extended support in Gateway API, so not every implementation honors it; see decision 7.

**5. Edits are reversible and marked.** Before the first edit the router records, in an annotation on the route (`expo.aleynikov.org/split`: experiment name and the original weights per rule), what it changed. Added rules carry the rule name `expo-<experiment short name>`. `CleanupSplit` removes the experiment `backendRef`s and the named rules, restores each rule's recorded weights only where the experiment `backendRef` is still present (a rule that someone else rewrote in between is left as they wrote it), and removes the annotation. A route already annotated for a different experiment is a conflict, which `checkCanaryConflict` normally catches first.

**6. Manager flag and `auto`.** One new flag: `--traffic-backend=nginx|gateway|auto` (default `nginx`). `auto` resolves once at startup through the RESTMapper: `gateway` when the `HTTPRoute` kind of `gateway.networking.k8s.io/v1` is served, otherwise `nginx`. The resolved backend is logged at startup and named in the `TrafficRouted` condition message, so it is visible on every split Experiment without a schema change. Explicit `gateway` with the kind missing fails at startup. *Alternative:* per-reconcile or per-host detection — rejected for this change as needless API churn; a mixed cluster that picks the wrong backend gets a clear "no HTTPRoute for host" status error rather than a silent no-op.

**7. Divergence guard now.** The webhook and `exp lint` gain a hook that rejects/warns on fields the active backend cannot honor. Its list is empty today. `match.cookie` under `gateway` is a candidate, since it depends on regular-expression header matching; it is documented, not rejected, because support depends on the Gateway implementation, which the controller cannot see.

**8. Watches, cache and RBAC are conditional.** Production routes do not carry the experiment label, so under `gateway` the cache holds all `HTTPRoute`s (normally few) and the controller watches them with `Watches`, mapping a route to its experiment through the `expo.aleynikov.org/split` annotation, so a revert by another writer is re-applied. Nothing about `HTTPRoute` is registered under `nginx`, so a cluster without the CRDs never watches a missing type. RBAC adds `httproutes` `get;list;watch;update;patch`; no `create`, `delete` or `referencegrants`.

## Risks / Trade-offs

- **Expo edits an object it does not own.** A GitOps tool that manages the production route with self-heal will revert the experiment's weights, and Expo will re-apply them → document that the route needs `ignoreDifferences` on `/spec/rules` (as Argo Rollouts' Gateway API plugin requires), and keep edits reversible and marked (decision 5).
- **Concurrent writers.** The router updates the route with optimistic concurrency (resourceVersion) and retries on conflict; it never blind-overwrites.
- **Two routers double the behavior surface** → one spec (`traffic-backend`) pins identical observable behavior for shared fields, and e2e runs both paths.
- **Gateway implementations vary in match support** → core weighted `backendRefs` and exact header matches are Core support; the cookie mapping is Extended and documented as implementation-dependent.
- **Weight overflow.** Gateway API caps a weight at 1,000,000. With `W * 100` per rule this holds unless a production rule's weights already sum above 10,000; the router reports that as a status error instead of writing an invalid route.
- **RBAC/dependency added for a path many clusters won't use** → the `gateway` RBAC and the `sigs.k8s.io/gateway-api` import are inert when the backend is `nginx`.

## Migration Plan

Ship with default `--traffic-backend=nginx`; existing deployments are unchanged. Operators opt into `gateway` (or `auto`) via the Helm value, once their production hosts are served by `HTTPRoute`s in the experiments' namespaces. Before switching backends, disable running split experiments (or let them expire), since each backend cleans up only its own routing. Rollback is flipping the flag back; experiment files need no edits either direction.

## Open Questions

- Per-host `auto` (use `gateway` when an `HTTPRoute` serves the host, else `nginx`) would suit mixed clusters better than a startup-wide choice. Deferred: it changes only router selection, not the specs for either backend.
