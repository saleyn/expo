# Proposal

## Why

`split` mode is hard-wired to ingress-nginx canary annotations (`internal/controller/canary.go`), so the experiment API *reads* as controller-neutral (`traffic`, `trafficPercent`, `host`, `match`) while only one data-plane can realize it. Clusters that standardize on Gateway API cannot use `split` at all, and the one documented functional gap — a percentage *inside* a matched rule (`docs/api.md`) — is structurally impossible with annotations but natural with Gateway API weighted `backendRefs`. We want both data-planes supported behind the **same experiment file format**, selected by the operator, not the experiment author.

## What Changes

1. **Introduce a `TrafficRouter` abstraction** in the controller with two implementations: `nginx` (the current canary Ingress + annotations) and `gateway` (weighted `backendRefs` on the production Gateway API `HTTPRoute`). `reconcileSplitMode` and the split-mode cleanup path delegate to the selected router.
2. **Operator selects the backend at the manager level**, not per experiment: a new `--traffic-backend=nginx|gateway|auto` flag (set via the Helm chart's manager args), where `auto` picks `gateway` when the cluster serves the Gateway API `HTTPRoute` kind and falls back to `nginx`.
3. **The experiment file format is unchanged.** `ExperimentSpec` and `TrafficMatch` keep every existing field; `traffic`, `trafficPercent`, `host`, and `match` map onto whichever backend is active with identical observable behavior for the current fields.
4. **The `gateway` backend adjusts the production route rather than creating one.** Gateway API gives a tie between two routes for the same host and path to the older route, so a separate experiment route would receive no traffic. Instead the router finds the `HTTPRoute` that serves the experiment's `host` in its namespace, adds the experiment Service as a weighted backend (and header/cookie match rules), records what it changed, and restores the route on cleanup. The parent Gateway and production backends come from that route, so no extra operator flags are needed.
5. **Backend-aware cleanup and conflict handling**: the split-mode teardown undoes the right change (deletes the canary Ingress, or restores the `HTTPRoute`), and the one-experiment-per-host rule applies regardless of backend.
6. **Validation guards future divergence**: the webhook and `exp lint` reject (or warn on) fields that only one backend can honor, so "same syntax" never silently means "different results". No such field exists today; this establishes the rule for later additions such as a percentage-within-match.
7. **New RBAC and watches** for `httproutes` (`get`, `list`, `watch`, `update`, `patch`), added only on the `gateway` path.

This change is **not BREAKING**: the default backend is `nginx`, and an unconfigured controller behaves exactly as today.

## Capabilities

### New Capabilities

- `traffic-backend`: Pluggable data-plane behind `split` mode. Owns backend selection (operator-level, `nginx`/`gateway`/`auto`), the `TrafficRouter` contract both implementations satisfy, how the `gateway` path finds and reversibly edits the production `HTTPRoute`, and the rule that the experiment file format is identical across backends.

### Modified Capabilities

- `traffic-routing`: The `split` requirement is generalized from "the controller creates a Service and canary Ingress using NGINX annotations" to "the controller creates a Service and weighted routing via the configured traffic backend." The one-experiment-per-host isolation and disable/cleanup requirements become backend-agnostic. `none` and `all` modes are unchanged.

## Impact

- **Code**: `internal/controller/canary.go` (the `nginx` router), `internal/controller/traffic_router.go` (the seam), `internal/controller/experiment_controller.go` (`reconcileSplitMode`, split cleanup, `checkCanaryConflict`, `SetupWithManager` watches), new `gateway` router, `cmd/main.go` (flag), `internal/controller/cache.go`, `api/v1/experiment_webhook.go` and `cmd/exp/cmd/lint.go` (divergence guard).
- **CRD / experiment file**: no schema change; same YAML runs on both backends.
- **Dependencies**: new Go module `sigs.k8s.io/gateway-api` (types only).
- **RBAC**: add `gateway.networking.k8s.io` `httproutes` verbs, used only when `gateway` is active. No `create`/`delete`, no `referencegrants`.
- **Operations**: a GitOps tool that manages production `HTTPRoute`s must ignore differences in their rules, or it will revert experiment weights.
- **Deploy / CI**: Helm chart exposes the backend flag; e2e gains a Gateway-implementation path alongside the existing ingress-nginx path.
- **Docs**: `docs/api.md` split-mode section documents the two backends and their prerequisites.
