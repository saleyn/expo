# Tasks

## 1. Experiment group field and validation

- [ ] 1.1 Add the optional `experimentGroup` field to `ExperimentSpec` (`api/v1/experiment_types.go`) with a kebab-case pattern/length validation, regenerate the CRD and deepcopy; verify `make manifests generate` produces the field and `go build ./...` passes
- [ ] 1.2 Reject `experimentGroup` under the `nginx` backend via the divergence guard from `add-pluggable-traffic-backend` (webhook + `exp lint`), and accept it under `gateway`; verify unit tests for both a rejected (nginx) and accepted (gateway) case

## 2. Edge tag decision and trust boundary

- [ ] 2.1 In the gateway router, for a grouped experiment, generate the edge route so membership is decided once (weight and/or `match`) and the selected branch sets the group tag (promoted routing header + the configured carrier, e.g. a baggage entry); verify a unit test asserts the rendered edge rule sets the tag only on the selected branch
- [ ] 2.2 Add edge filters that strip any inbound experiment tag (baggage entry and promoted header) from external traffic before the membership decision; verify a unit test asserts the strip filter precedes the set filter on the edge route

## 3. Per-hop variant routing

- [ ] 3.1 For each grouped experiment, add a header-match rule to the production route serving its host that sends tag-present requests to the experiment Service and lets others fall through to production, reusing the gateway backend's reversible/annotated edit path; verify a unit test asserts the added rule and its fall-through
- [ ] 3.2 Extend `CleanupSplit` to remove the group's edge filters and per-hop variant rules and restore the routes; verify a unit test confirms full restoration and idempotence

## 4. Observability

- [ ] 4.1 Expose the controller-generated group→service mapping (e.g. a gauge or the `expo_experiment_info` `group` label) so dashboards can join propagation coverage to experiments; verify a unit test asserts the mapping series for a grouped experiment
- [ ] 4.2 Document the propagation-coverage signal (tagged requests reaching each variant vs. total) as a data-plane/app-emitted Prometheus metric with example PromQL to detect a hop that dropped the carrier; verify the metrics doc lists it and links the join label

## 5. Documentation

- [ ] 5.1 Add a tag-propagation guide under `docs/` covering: the carrier propagation prerequisite (OpenTelemetry baggage or a mesh-propagated header) and that it needs no OTel metrics/tracing pipeline, the promoted routing header, the edge strip/set trust boundary, the production fallback on an absent tag, and a worked two-service `experimentGroup` example; verify it is linked in `mkdocs.yml` and `mkdocs build` passes
- [ ] 5.2 Update `docs/architecture.md` to describe tag propagation as a split-mode strategy on the gateway backend: membership decided once at the edge, carried across hops by the chosen carrier, routed per hop on the promoted header, with production fallback when the tag is absent; extend the traffic-flow narrative/diagram to show the edge decision and a multi-service `experimentGroup` path, and link the new guide; verify `mkdocs build` succeeds and the architecture page renders the multi-service flow
- [ ] 5.3 Update the `split`-mode documentation in `docs/api.md` and `docs/experiment-file.md` to document the optional `experimentGroup` field and note the edge-only vs. tag-propagated behavior, replacing the current edge-only limitation note with a pointer to the tag-propagation guide; verify `mkdocs build` succeeds

## 6. End-to-end verification

- [ ] 6.1 In a k3d run with the `gateway` backend and a Gateway implementation that can route on the promoted header, deploy a two-service `experimentGroup` with carrier-propagating apps (baggage or a mesh header) and verify a request selected at the edge reaches both services' variants, while an unselected request and a request through a non-propagating hop reach production; verify both outcomes on fresh connections
