# Design

## Context

See proposal.md - Why. Today `reconcileSplitMode` (`internal/controller/experiment_controller.go`) inlines the Service plus a canary Ingress whose annotations come from `canaryAnnotations` (`internal/controller/canary.go`). The canary Ingress backend is only the experiment Service; ingress-nginx merges it with a pre-existing production Ingress on `host` and does the weighting. Split cleanup (`cleanupResources`) deletes the Ingress by the name from `ingressNameFor`, and `checkCanaryConflict` enforces one experiment per host. The manager (`cmd/main.go`) is configured purely by flags; the client-side `globals` concept (`cmd/exp/cmd/globals.go`) is read only by the CLI and Helm chart, never by the controller.

## Goals / Non-Goals

**Goals:**
- One `TrafficRouter` seam that both the `nginx` and `gateway` paths satisfy, so `reconcileSplitMode`, split cleanup, and conflict checks stay backend-agnostic.
- Backend chosen once at the manager level; the experiment file never names a backend.
- Default behavior byte-for-byte identical to today (`nginx`), so the change is non-breaking and the `gateway` path is additive.

**Non-Goals:**
- No new experiment-author field, and no percentage-within-match capability in this change (the webhook/lint guard only reserves the rule for later).
- No session affinity / consistent-hashing work; stickiness stays a documented non-feature.
- No change to `none` or `all` modes.

## Decisions

**1. A `TrafficRouter` interface, selected at startup.**
`type TrafficRouter interface { ReconcileSplit(ctx, exp) error; CleanupSplit(ctx, exp) error }`. `nginxRouter` wraps the current body; `gatewayRouter` builds the `HTTPRoute`. The reconciler holds one `router` chosen in `main.go` from `--traffic-backend`. *Alternative considered:* per-Experiment backend field — rejected because it leaks a cluster fact into the author's file and breaks the "same file everywhere" goal.

**2. Backend facts that only `gateway` needs live on manager flags**, mirroring existing flags like `--valid-cluster-names`: `--traffic-backend=nginx|gateway|auto`, `--gateway-parent-ref` (namespace/name[/sectionName] of the parent `Gateway`), and production-backend resolution (a label/name convention resolved the metadata-only way `countBaselinePods` already reads pods). `nginxRouter` ignores these. *Alternative:* discover the production Service from the existing Ingress — rejected as brittle and nginx-specific.

**3. `auto` detection** uses a RESTMapper/discovery check for the `HTTPRoute` GVK plus presence of the configured parent Gateway; resolves once at startup and is logged and surfaced on status. *Alternative:* per-reconcile detection — rejected as needless API churn for a value that does not change at runtime.

**4. Weight mapping.** `nginx` keeps the 0–100 `canary-weight`. `gateway` sets `backendRef` weights to `trafficPercent` (experiment) and `100 - trafficPercent` (production); Gateway API treats weights as relative, so this yields the same share without special-casing.

**5. Watches and cache are conditional.** `SetupWithManager` adds `Owns(&gatewayv1.HTTPRoute{})` and `cache.go` adds the `HTTPRoute` `ByObject` label selector only when the `gateway` backend is active, so a cluster without the CRDs never tries to watch a missing type.

**6. Divergence guard now, before any divergent field exists.** The webhook and `exp lint` gain a hook that rejects/warns on fields the active backend cannot honor. Today it is a no-op list; it exists so a future `matchPercent` (gateway-only) cannot silently no-op under `nginx`.

## Risks / Trade-offs

- **Gateway path owns a route on the production host and must name the production backend** → operator supplies both via flags; a missing/ambiguous production backend yields a clear status error rather than a partial route (see `traffic-backend` spec).
- **`HTTPRoute` is a new GVK the cluster may lack** → `auto` falls back to `nginx`; explicit `gateway` with missing CRDs fails loudly at startup, not per-experiment.
- **Two routers double the behavior surface** → one spec (`traffic-backend`) pins identical observable behavior for shared fields, and e2e runs both paths.
- **Gateway implementations vary in match/affinity support** → scope the `gateway` path to core weighted + header/cookie match; document supported implementations rather than promising uniformity.
- **RBAC/dependency added for a path many clusters won't use** → the `gateway` RBAC and the `sigs.k8s.io/gateway-api` import are inert when the backend is `nginx`; only the Helm value and ClusterRole entries differ.

## Migration Plan

Ship with default `--traffic-backend=nginx`; existing deployments are unchanged. Operators opt into `gateway` (or `auto`) via the Helm value, after installing the Gateway API CRDs and provisioning a parent Gateway. Rollback is flipping the flag back to `nginx`; experiment files need no edits either direction.

## Open Questions

- Exact flag surface for resolving the production backend (single global Service vs. per-namespace label convention) — deferrable; it changes flag parsing only, not the specs, the `TrafficRouter` seam, or the task breakdown.
