# Tasks

## 1. Metric definitions and registration

- [x] 1.1 Create `internal/metrics/metrics.go` defining the `expo_`-prefixed counters and gauges (`expo_experiment_auto_disables_total`, `expo_git_webhook_events_total`, `expo_admission_reviews_total`, `expo_traffic_backend_info`) with their label sets; verify `go build ./...` and a unit test asserting metric names/labels via `testutil.CollectAndCompare`
- [x] 1.2 Register the new metrics on `metrics.Registry` alongside `buildInfo` and set `expo_traffic_backend_info{backend="nginx"}` at startup in `cmd/main.go`; verify a scrape of the test metrics handler lists the new series

## 2. Fleet-state collector

- [x] 2.1 Implement `ExperimentCollector` (`Describe`/`Collect`) that lists Experiments from the manager cache and emits `expo_experiment_info`, `expo_experiment_condition`, `expo_experiment_traffic_percent` (split only), `expo_experiment_pods_ready`, and `expo_experiment_pods_desired`; verify a unit test with a fake cache asserts one `info` series per experiment and correct condition/percent/readiness values; the reconciler writes `status.podsReady` from the owned workload so the readiness gauges have a source
- [x] 2.2 Verify the collector emits no series for a deleted experiment and no `traffic_percent` series for `none`/`all` experiments; verify a unit test covers both absence cases
- [x] 2.3 Register the collector on `metrics.Registry` in `cmd/main.go` using the manager's cache reader; verify the manager starts and the endpoint exposes `expo_experiment_info`. Registered in `cmd/main.go`; `test/e2e/metrics_test.go` scrapes `expo_experiment_info` from the live endpoint

## 3. Lifecycle counter emission

- [x] 3.1 Increment `expo_experiment_auto_disables_total{reason="ttl"}` inside the TTL disable branch of `handleTTLExpiration` (`internal/controller/experiment_controller.go`); verify a unit test that an expired experiment increments it once and a re-reconcile does not
- [x] 3.2 Increment `{reason="merge"}` and `{reason="branch_delete"}` with the `provider` label in the disable paths of `internal/webhook/handler.go`; verify unit tests drive a merge and a branch-delete event and assert one increment each

## 4. Webhook counter emission

- [x] 4.1 Increment `expo_git_webhook_events_total{provider,result}` in `internal/webhook/server.go` for each terminal outcome of `authorize`/handler routing (accepted, rejected_signature, rejected_parse, ignored, error); verify unit tests for a valid request and an invalid-signature request assert the matching label set
- [x] 4.2 Increment `expo_admission_reviews_total{result,reason}` in `ValidateExperiment` (`internal/webhook/admission.go`) at each allow/deny return, with `reason` from the fixed validation steps; verify a unit test per rejection reason and one allowed case

## 5. Documentation

- [x] 5.1 Add a metrics reference under `docs/` (e.g. `docs/metrics.md`) listing every `expo_` metric with type, labels, and meaning, noting the upstream controller-runtime/client-go metrics operators should use for reconcile/API/webhook health, and give example PromQL (failed-experiment count, TTL-disable rate, signature-rejection alert); verify the page is linked from `mkdocs.yaml` and `mkdocs build` succeeds
- [x] 5.2 Update `docs/architecture.md` to describe observability as a part of the system: that the controller exposes `expo_` metrics (fleet state via a scrape-time cache collector, lifecycle/webhook counters) on the existing metrics endpoint, scraped by the existing `ServiceMonitor`, with no API-server load; add or annotate the metrics endpoint in the components diagram and link the new metrics reference; verify `mkdocs build` succeeds and the architecture page renders the metrics flow

## 6. Integration verification

- [x] 6.1 In an envtest/k3d run, create a mix of `none`/`split`/`all` experiments, trigger a TTL disable, and scrape the live endpoint; verify the `expo_experiment_info` counts, the split `traffic_percent`, and the `auto_disables_total{reason="ttl"}` increment all appear as specified. `test/e2e/metrics_test.go` does this through a port-forward with the service-account token, and also checks the pod gauges and that a deleted experiment leaves no series; passed in `make test-k3d` (36 of 36 specs)
