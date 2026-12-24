# Tasks

## 1. Experiment group field and validation

- [x] 1.1 Add the optional `experimentGroup` field to `ExperimentSpec` (`api/v1/experiment_types.go`) with a kebab-case pattern/length validation, regenerate the CRD and deepcopy; verify `make manifests generate` produces the field and `go build ./...` passes
- [x] 1.2 Reject `experimentGroup` under the `nginx` backend via the divergence guard from `add-pluggable-traffic-backend` (webhook + `exp lint`), and accept it under `gateway`; verify unit tests for both a rejected (nginx) and accepted (gateway) case

## 2. Edge tag decision and trust boundary

- [x] 2.1 In the gateway router, for a grouped experiment, generate the edge route so membership is decided once (weight and/or `match`) and the selected branch sets the group tag (promoted routing header + the configured carrier, e.g. a baggage entry); verify a unit test asserts the rendered edge rule sets the tag only on the selected branch
- [x] 2.2 Add a `--group-edge-isolation` manager flag (default off) in `cmd/main.go`, pass it to the reconciler and to the admission webhook through a setter like `SetTrafficBackend`; verify a unit test shows the flag is off by default and the reconciler reads it
- [x] 2.3 Recognize the route role annotation `expo.aleynikov.org/tag-role: edge|internal` on HTTPRoutes; with the flag on, a grouped experiment whose host route lacks `tag-role: edge` reports a configuration error and changes no route; verify unit tests for the missing-annotation case (error, route unchanged) and the edge case (proceeds)
- [x] 2.4 Reject `experimentGroup` at admission when the flag is off, with a message that names `--group-edge-isolation`; verify a webhook unit test for the rejected (flag off) and accepted (flag on, gateway) cases
- [x] 2.5 With the flag on, verify that every rule of the edge route removes `x-expo-group` and `baggage` (the platform writes the strip); a grouped experiment whose edge route lacks the strip on any rule reports a configuration error and changes no route; verify unit tests for a route missing the strip on one rule (error, route unchanged) and a route with the strip on every rule (proceeds, strip order checked)
- [x] 2.6 On each rule a grouped experiment weights, move the tag strip from the rule to every production backend ref, and set both headers on the experiment ref, so a data plane that applies rule-level header changes after ref-level ones (Envoy's default) cannot remove the tag; record the move in the split record and put the strip back on cleanup; reject a production ref that has its own request header filter; verify unit tests for the move, a rule with other header changes, restore to the original spec, repeated reconcile, the rejection, and an ungrouped split leaving ref strips alone, and an envtest spec for reconcile twice and cleanup

## 3. Per-hop variant routing

- [x] 3.1 Per-hop variant routing on a separate internal route: the variant rules for a grouped experiment go on an HTTPRoute annotated `expo.aleynikov.org/tag-role: internal`, not on the edge route, because the edge route is the externally reachable one and must hold no tag matches; the internal route carries a header-match rule that sends tag-present requests to the experiment Service and lets others fall through to production; verify a unit test asserts the internal rule, its fall-through, and that the edge route gains no match rule
- [x] 3.2 Extend `CleanupSplit` (covers the internal-route rules from 3.1, and moves the edge strip back from the production refs to the rule) to remove the group's edge filters and per-hop variant rules and restore the routes; verify a unit test confirms full restoration and idempotence

## 4. Observability

- [x] 4.1 Expose the controller-generated group→service mapping (e.g. a gauge or the `expo_experiment_info` `group` label) so dashboards can join propagation coverage to experiments; verify a unit test asserts the mapping series for a grouped experiment
- [x] 4.2 Document the propagation-coverage signal (tagged requests reaching each variant vs. total) as a data-plane/app-emitted Prometheus metric with example PromQL to detect a hop that dropped the carrier; verify the metrics doc lists it and links the join label

## 5. Documentation

- [x] 5.1 Add a tag-propagation guide under `docs/` covering: the carrier propagation prerequisite (OpenTelemetry baggage or a mesh-propagated header) and that it needs no OTel metrics/tracing pipeline, the promoted routing header, the edge strip/set trust boundary, the production fallback on an absent tag, and a worked two-service `experimentGroup` example; verify it is linked in `mkdocs.yaml` and `mkdocs build` passes
- [x] 5.2 Update `docs/architecture.md` to describe tag propagation as a split-mode strategy on the gateway backend: membership decided once at the edge, carried across hops by the chosen carrier, routed per hop on the promoted header, with production fallback when the tag is absent; extend the traffic-flow narrative/diagram to show the edge decision and a multi-service `experimentGroup` path, and link the new guide; verify `mkdocs build` succeeds and the architecture page renders the multi-service flow
- [x] 5.3 Update the `split`-mode documentation in `docs/api.md` and `docs/experiment-file.md` to document the optional `experimentGroup` field and note the edge-only vs. tag-propagated behavior, replacing the current edge-only limitation note with a pointer to the tag-propagation guide; verify `mkdocs build` succeeds

## 6. End-to-end verification

- [x] 6.1 In a k3d run with the `gateway` backend and a Gateway implementation that can route on the promoted header, deploy a two-service `experimentGroup` with carrier-propagating apps (baggage or a mesh header) and verify a request selected at the edge reaches both services' variants, while an unselected request and a request through a non-propagating hop reach production; verify both outcomes on fresh connections. Specs written in `test/e2e/tag_propagation_test.go` (labelled `gateway`, run by `make test-k3d-gateway`): the entry and leaf each run `test/images/propagator`, which copies and promotes the carrier. They check that every chain answer pairs the variants (none mixed), the edge share, the internal route, the forged-tag strip, and restore. Passed on k3d with Envoy Gateway 1.10.1 (7 of 7 gateway specs): edge share 48.7%, chain 461 variant / 539 production with none mixed, forged tag 51.0%. The first runs found that a rule-level strip removed the tag on Envoy; task 2.6 fixed it.
