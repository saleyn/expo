# Tasks

## 1. TrafficRouter seam (nginx backend, no behavior change)

- [x] 1.1 Define `TrafficRouter` interface (`ReconcileSplit`, `CleanupSplit`)
  and a `nginxRouter` that wraps the current `reconcileSplitMode` body and
  `canaryAnnotations`; verify existing controller unit tests still pass
  unchanged
- [x] 1.2 Route `reconcileSplitMode` and the split-mode branch of
  `cleanupResources` through `r.router`, defaulting to `nginxRouter`; verify `go
  test ./internal/controller/...` passes with no diff in observable behavior
- [x] 1.3 Make `checkCanaryConflict` backend-agnostic (one experiment per host
  regardless of router) and verify the existing conflict test plus a new table
  case both pass

## 2. Backend selection at the manager

- [x] 2.1 Add `--traffic-backend=nginx|gateway|auto` (default `nginx`) in `cmd/main.go` and set `ExperimentReconciler.Router` from it; verify `go run ./cmd --help` lists it and an unset run still selects `nginx`
- [x] 2.2 Implement `auto` (RESTMapper check for the `gateway.networking.k8s.io/v1` `HTTPRoute` kind) resolved once at startup, failing at startup for explicit `gateway` without the kind; log the resolved backend and name it in the `TrafficRouted` condition message; verify a unit test covers resolve-to-gateway, fall-back-to-nginx and the explicit-gateway error

## 3. Gateway backend

- [x] 3.1 Add the `sigs.k8s.io/gateway-api` module (types only) and tidy; verify `go build ./...` succeeds
- [x] 3.2 Implement production route lookup: the one `HTTPRoute` in the experiment's namespace whose `spec.hostnames` contains `host`; zero or several matches return an error naming the host (and the routes), with no write; verify unit tests for none, one and several
- [x] 3.3 Implement `gatewayRouter.ReconcileSplit`: record original weights in the `expo.aleynikov.org/split` annotation, scale each rule's backend weights by `(100 - p)` and add the experiment Service (port 80) at `p * W`, add `expo-<name>` header/cookie match rules from `spec.match`, update with optimistic concurrency, reject weights over 1,000,000; verify a unit test asserts the rewritten route for a representative Experiment, re-weighting on a `trafficPercent` change, and idempotence
- [x] 3.4 Implement `gatewayRouter.CleanupSplit`: remove the experiment backend refs and `expo-<name>` rules, restore recorded weights only where the experiment ref is still present, drop the annotation; verify unit tests for a full restore, a rule rewritten by another writer, and idempotence when already restored or the route is gone
- [x] 3.5 Report route lookup and weight errors as `TrafficRouted=False` with a clear message; verify a unit test asserts the condition/message and that the route is unchanged

## 4. Watches, cache, and RBAC (gateway path only)

- [x] 4.1 Under `gateway` only, cache all `HTTPRoute`s and add `Watches(&gatewayv1.HTTPRoute{})` mapping a route to its experiment through the `expo.aleynikov.org/split` annotation; verify the manager starts cleanly under `nginx` on a cluster without the Gateway CRDs
- [x] 4.2 Add `gateway.networking.k8s.io` `httproutes` `get;list;watch;update;patch` RBAC markers, regenerate `config/rbac/role.yaml`, and verify `make manifests` produces no further diff

## 5. Divergence guard

- [x] 5.1 Add a backend-capability check in `api/v1/experiment_webhook.go` and
  `cmd/exp/cmd/lint.go` that rejects/warns on split fields the active backend
  cannot honor (empty list today); verify a unit test exercises the hook with a
  simulated gateway-only field under `nginx`

## 6. Chart, docs, and end-to-end

- [x] 6.1 Expose the traffic-backend flag in both install paths: the kustomize
  manager args (`config/manager/manager.yaml`) and a `manager.trafficBackend`
  value in a controller Helm chart generated with the kubebuilder Helm plugin
  (`dist/chart`); verify `helm template` renders the manager args for `nginx`,
  `gateway` and `auto` (`make controller-chart-check`)
- [x] 6.2 Update `docs/api.md` split-mode section to document the two backends,
  their prerequisites (a production `HTTPRoute` per host in the experiment's
  namespace, and `ignoreDifferences` on its rules under GitOps), and that the
  experiment file is identical; verify the documented example applies unchanged
  on both backends
- [x] 6.3 Add an e2e path that stands up a Gateway implementation with a
  production `HTTPRoute` and asserts a `split` Experiment weights it and that
  disabling restores it, alongside the existing ingress-nginx path; verify both
  e2e paths pass in CI
- [x] 6.4 Add detailed Expo architecture document with design and diagrams.
- [x] 6.5 In the architecture doc include reasoning for main decision points
  and options.

## 7. Integration verification

- [x] 7.1 Apply one byte-identical `split` experiment file to an `nginx`-backed
  cluster and a `gateway`-backed cluster (k3d) and verify both route the
  configured percentage to the experiment on fresh connections

## 8. Follow-ups from the implementation review

- [x] 8.1 Wire the admission validator to the backend guard so that a `split`
  Experiment with a backend-specific field is rejected at admission, not only by
  the controller and `expo lint`.
- [x] 8.2 Replace the hard-coded `ghcr.io/saleyn/experiment-k8s-controller` in
  `imageForBranch` with the image the controller is deployed with, or make the
  registry configurable.
- [x] 8.3 Remove the leftover kubebuilder Helm plugin artifacts from the Makefile:
  the `curl | bash` install-helm target and the duplicate `HELM ?= helm` variable.
- [x] 8.4 Decide whether `dist/install.yaml` stays gitignored or is committed for
  release, and make `.gitignore` and the release workflow agree with that choice.
