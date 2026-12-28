# Tasks

## 1. Budget check (controller)

- [x] 1.1 Replace the one-split-per-host refusal in `checkCanaryConflict` with a
  per-host budget that sums the active split peers' `trafficPercent` and refuses
  when the total would exceed 20; verify `go test ./internal/controller/ -run
  TestCanary` passes with cases at 5+10, 15+10 (refused) and 20 on two hosts
  (both allowed).
- [x] 1.2 Add a condition reason for a budget refusal and set `TrafficRouted=False`
  with it when an Experiment is refused; verify a unit test asserts the reason
  and that routing is not changed.
- [x] 1.3 Emit a Kubernetes Event when a budget refusal happens; verify an envtest
  spec sees the Event on a refused Experiment.
- [x] 1.4 Document the budget and the new reason in `docs/` (where split routing is
  described) and update the `expo_experiment_condition_reason` note in
  `docs/metrics.md` with the new reason; verify the doc names the 20% limit and
  the reason string.

## 2. nginx backend: per-host splitter

- [x] 2.1 Render the per-host splitter ConfigMap (weighted `split_clients` mapping to
  each experiment Service) from the host's split peers; verify a unit test checks
  the rendered weights match each `trafficPercent`.
- [x] 2.2 Create and delete the splitter Deployment and Service per shared host, and
  point the canary Ingress at the splitter with the host's total weight; verify an
  envtest spec with two split Experiments on one host sees one splitter and a
  canary Ingress targeting it.
- [x] 2.3 Keep the single-Experiment host on the direct canary Ingress; verify the
  existing canary tests still pass unchanged.
- [x] 2.4 Health-check the splitter and fall back to the direct canary Ingress when
  it has no ready pod; verify a test covers the fallback.
- [x] 2.5 Document the splitter in `docs/` under the nginx backend; verify the doc
  describes when a splitter is created.

## 3. gateway backend: several weighted backends

- [x] 3.1 Add each split Experiment's weighted backend to every rule of the host's
  HTTPRoute, leaving the production remainder; verify a unit test checks 5+10 gives
  85% production.
- [x] 3.2 Remove only the disabled Experiment's backend and restore the route when
  the last one is removed; verify an envtest spec for one Experiment's disable
  leaves the other's backend in place.
- [x] 3.3 Document the gateway weights for shared hosts; verify the doc shows the
  weight arithmetic.

## 4. Integration checks

- [ ] 4.1 Run `make test` and confirm the full controller suite passes (requires the
  port 8080 conflict with the demo cluster to be resolved, or the suite run on a
  machine without the demo cluster).
- [ ] 4.2 Run `openspec validate share-canary-host --strict` and confirm it passes.
- [ ] 4.3 On expo-demo, create two split Experiments on one host (5% and 10%) and
  confirm the splitter splits traffic about 5:10 under nginx, then confirm the
  budget refuses a third at 10%.
