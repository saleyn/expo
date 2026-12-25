# Tasks

## 1. Status API types and CRD

- [x] 1.1 Add `TrafficStatus` (`backend string`, `route *RouteStatus`) and
  `RouteStatus` (`name string`, `parentRef string`) types in
  `api/v1/experiment_types.go`, and a `Traffic *TrafficStatus` field on
  `ExperimentStatus`; verify `go build ./...` compiles.
- [x] 1.2 Regenerate deepcopy and the CRD manifest with `make generate
  manifests`; verify `git diff --exit-status config/crd/bases` is clean after
  committing the regenerated files, and that
  `config/crd/bases/expo.aleynikov.org_experiments.yaml` now carries the
  `status.traffic` schema.

## 2. Error model carries a reason

- [x] 2.1 Add a `reason` field to `trafficConfigError` in
  `internal/controller/traffic_router.go` with an accessor, keep `configErrorf`
  defaulting it to `TrafficConfigError`, and add a `configErrorWithReason`
  (or equivalent) constructor; verify a unit test asserts the default reason is
  `TrafficConfigError` and a reason set explicitly survives `fmt.Errorf("%w")`
  wrapping via `errors.AsType`.

## 3. Gateway backend: parent acceptance and reasons

- [x] 3.1 In `internal/controller/gateway_router.go`, tag the `matches == 0`
  error with reason `NoMatchingRoute`; verify a `gateway_router_test.go` case
  asserts the reason for the no-route case and that the "several routes" case
  still carries `TrafficConfigError`.
- [x] 3.2 After weights are applied, read the matched `HTTPRoute`'s
  `status.parents[]` and, when no entry has `Accepted=True`, return a
  `ParentNotAccepted` error naming the parent as `namespace/name` from the
  route's `parentRefs`; verify a test with a route whose parent is not accepted
  gets reason `ParentNotAccepted`, and a test with `Accepted=True` succeeds.
- [x] 3.3 Detect a missing `HTTPRoute` kind at reconcile (List fails because the
  kind is not served) and return reason `CRDsMissing`; verify a test simulating
  the missing kind asserts the reason.
- [x] 3.4 Surface the matched route name and parentRef to the reconciler (return
  value or set on `g.r`/status), so step 4 can record them; verify a test reads
  the matched route identity after a successful split reconcile.

## 4. Reconciler: status facts, reason mapping, events

- [x] 4.1 Populate `status.traffic.backend` for every reconcile and
  `status.traffic.route` only under the gateway backend when a route matched, in
  `internal/controller/experiment_controller.go`; verify a controller test
  asserts `backend: gateway` + route/parentRef under the gateway router and
  `backend: nginx` with no route under the nginx router.
- [x] 4.2 Map the typed error reasons (`NoMatchingRoute`, `ParentNotAccepted`,
  `CRDsMissing`, default `TrafficConfigError`) at the `setCondition(...,
  ConditionTrafficRouted, ...)` call site, and gate `TrafficReady=True` on a
  successful parent-acceptance outcome; verify a test asserts each reason maps
  to the right `TrafficRouted` reason and that an unaccepted parent yields
  `False/ParentNotAccepted` instead of `True`.
- [x] 4.3 Add an `EventRecorder` field to `ExperimentReconciler`, wire
  `mgr.GetEventRecorder(...)` in `cmd/main.go`, and emit an Event only when
  the `TrafficRouted` condition's status or reason changes versus the stored
  condition; verify a test asserts one Event on a transition and none on a
  no-change reconcile.

## 5. Integration verification

- [x] 5.1 Run `go test ./internal/controller/... ./api/...` and the lint/vet
  gates (`make test lint` or the repo equivalent); verify the full suite passes
  and `kubectl describe experiment` output (or an envtest equivalent) shows
  `status.traffic` and the `TrafficRouted` reason for an unaccepted-parent
  experiment.

## 6. Ready condition

- [x] 6.1 Re-evaluate `Ready` after every pass of an enabled experiment in
  `internal/controller/experiment_controller.go`; verify tests assert that a
  ready experiment turns `Ready=False` on a rejected route, an invalid spec and
  a failed resource, and recovers from each.
- [x] 6.2 Gate `Ready` on pod health (rollout complete and desired pods ready) for
  Deployments and StatefulSets, with reason `PodsNotReady`; verify tests cover
  no pods, too few pods, old pods hiding a failed rollout, an unobserved
  generation, zero replicas, and a workload that is missing.
- [x] 6.3 Verify with a running manager that `Ready` follows workload status
  changes without a spec change.
- [x] 6.4 Document `PodsNotReady` in `docs/`, and give the e2e experiment that
  expects `Ready=True` an image that runs.
- [x] 6.5 Run the full unit and envtest suites and lint.
- [x] 6.6 Keep a condition's `lastTransitionTime` when its status is the same as
  before the pass, so an unchanged pass writes no status; verify a test asserts
  no status write, and make the split-mode spec that raced with those writes
  retry on conflict.
- [x] 6.7 Raise unit test coverage above 92%, with tests for the failure paths of
  cleanup, route writes and mode changes.
