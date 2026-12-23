# Tasks

## 1. TrafficRouter seam (nginx backend, no behavior change)

- [ ] 1.1 Define `TrafficRouter` interface (`ReconcileSplit`, `CleanupSplit`) and a `nginxRouter` that wraps the current `reconcileSplitMode` body and `canaryAnnotations`; verify existing controller unit tests still pass unchanged
- [ ] 1.2 Route `reconcileSplitMode` and the split-mode branch of `cleanupResources` through `r.router`, defaulting to `nginxRouter`; verify `go test ./internal/controller/...` passes with no diff in observable behavior
- [ ] 1.3 Make `checkCanaryConflict` backend-agnostic (one experiment per host regardless of router) and verify the existing conflict test plus a new table case both pass

## 2. Backend selection at the manager

- [ ] 2.1 Add `--traffic-backend=nginx|gateway|auto` (default `nginx`), `--gateway-parent-ref`, and production-backend resolution flags in `cmd/main.go`; verify `go run ./cmd --help` lists them and an unset run still selects `nginx`
- [ ] 2.2 Implement `auto` detection (RESTMapper check for the `HTTPRoute` GVK + configured parent Gateway) resolved once at startup, logged and surfaced on status; verify a unit test covers both resolve-to-gateway and fall-back-to-nginx

## 3. Gateway backend

- [ ] 3.1 Add the `sigs.k8s.io/gateway-api` module (types only) and vendor/tidy; verify `go build ./...` succeeds
- [ ] 3.2 Implement `gatewayRouter.ReconcileSplit` building an `HTTPRoute` attached to the parent Gateway with weighted `backendRefs` (experiment=`trafficPercent`, production=`100-trafficPercent`) and header/cookie matches from `spec.match`; verify a unit test asserts the rendered route for a representative Experiment
- [ ] 3.3 Implement `gatewayRouter.CleanupSplit` deleting the `HTTPRoute` by name; verify a unit test confirms deletion and idempotence when absent
- [ ] 3.4 Report a clear status error when `gateway` is active but the parent Gateway or production backend is unresolved; verify a unit test asserts the condition/message and that no partial route is created

## 4. Watches, cache, and RBAC (gateway path only)

- [ ] 4.1 Add conditional `Owns(&gatewayv1.HTTPRoute{})` in `SetupWithManager` and an `HTTPRoute` `ByObject` label selector in `cache.go`, gated on the active backend; verify the manager starts cleanly under `nginx` on a cluster without the Gateway CRDs
- [ ] 4.2 Add `gateway.networking.k8s.io` `httproutes` (+ `referencegrants`) RBAC markers, regenerate `config/rbac/role.yaml`, and verify `make manifests` produces no further diff

## 5. Divergence guard

- [ ] 5.1 Add a backend-capability check in `api/v1/experiment_webhook.go` and `cmd/exp/cmd/lint.go` that rejects/warns on split fields the active backend cannot honor (empty list today); verify a unit test exercises the hook with a simulated gateway-only field under `nginx`

## 6. Chart, docs, and end-to-end

- [ ] 6.1 Expose the traffic-backend and gateway flags as Helm values on the manager Deployment; verify `helm template` renders the manager args for both `nginx` and `gateway` values
- [ ] 6.2 Update `docs/api.md` split-mode section to document the two backends, their prerequisites, and that the experiment file is identical; verify the documented example applies unchanged on both backends
- [ ] 6.3 Add an e2e path that stands up a Gateway implementation and asserts a `split` Experiment produces a weighted `HTTPRoute`, alongside the existing ingress-nginx path; verify both e2e paths pass in CI

## 7. Integration verification

- [ ] 7.1 Apply one byte-identical `split` experiment file to an `nginx`-backed cluster and a `gateway`-backed cluster (k3d) and verify both route the configured percentage to the experiment on fresh connections
