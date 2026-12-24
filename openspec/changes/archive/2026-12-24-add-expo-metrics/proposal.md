# Proposal

## Why

Expo already serves a Prometheus endpoint (controller-runtime registry + a `ServiceMonitor` in `config/prometheus/`), but it exposes only generic controller metrics and a `buildInfo` gauge. Operators cannot answer Expo-specific questions from metrics alone — how many experiments exist and in what phase, what traffic share a canary actually serves, whether TTL and merge cleanup are firing, or whether git-webhook signatures are being rejected. These are exactly the lifecycle concerns (TTL/cleanup, verifiable traffic split) that reviewers flag as the parts demos neglect. We add a small, deliberately-scoped set of domain metrics on the pipeline we already ship.

## What Changes

1. **Add a custom `prometheus.Collector`** registered on the existing controller-runtime registry that lists Experiments from the manager cache at scrape time and emits fleet-state gauges: `expo_experiment_info`, `expo_experiment_condition`, `expo_experiment_traffic_percent`, `expo_experiment_pods_ready`, `expo_experiment_pods_desired`. Scrape-time listing means series for deleted experiments disappear and cardinality stays bounded by experiment count, with no API-server load.
2. **Add lifecycle action counters** incremented at the transition, not per reconcile: `expo_experiment_auto_disables_total{reason,provider}` with `reason` in `{ttl, merge, branch_delete}`, covering `handleTTLExpiration` and the git-webhook merge/branch-delete disables.
3. **Add webhook ingress counters**: `expo_git_webhook_events_total{provider,result}` (result in `{accepted, rejected_signature, rejected_parse, ignored, error}`) and `expo_admission_reviews_total{result,reason}` (reason drawn from the validator's fixed steps). These complement, not duplicate, the free `controller_runtime_webhook_requests_total{code}`.
4. **Add a resolved traffic-backend gauge** `expo_traffic_backend_info{backend}` set once at startup (reports `nginx` today; reflects `gateway`/`auto` resolution once `add-pluggable-traffic-backend` lands, which will add its own backend-specific counters under this same capability).
5. **No new endpoint, port, dependency, or OpenTelemetry.** Everything registers on the existing `metrics.Registry` and is scraped by the existing `ServiceMonitor`. OTel tracing is explicitly out of scope and left to a future proposal.
6. **No CRD / experiment-file change.**

This change is **not BREAKING**: it only adds series on an endpoint operators already scrape.

## Capabilities

### New Capabilities

- `observability`: The metrics contract Expo exposes — the fleet-state gauges, lifecycle and webhook counters, and backend info, plus the constraints that collection is cache-backed (no API-server load) and label cardinality is bounded. Owns future metric additions, including the backend-specific counters from `add-pluggable-traffic-backend`.

### Modified Capabilities

(none — adding metrics does not change traffic, experiment, or webhook behavior.)

## Impact

- **Code**: new `internal/metrics/metrics.go` (metric definitions; a leaf package so `internal/webhook` can import it without a cycle), new `internal/controller/metrics.go` (`ExperimentCollector`), a `status.podsReady` update in the reconciler (`workloadPodsReady`), registration in `cmd/main.go` alongside `buildInfo`; counter increments at `internal/controller/experiment_controller.go` (`handleTTLExpiration`), `internal/webhook/handler.go` (merge/branch-delete disables), `internal/webhook/server.go` (git webhook `authorize`/routes), and `internal/webhook/admission.go` (`ValidateExperiment`).
- **Metrics endpoint**: new `expo_*` series on the existing registry; no new port or scrape config. The existing `ServiceMonitor` already selects it.
- **Dependencies**: none new at runtime (`github.com/prometheus/client_golang` is already imported). The `testutil` package used by the tests adds the indirect, test-only module `github.com/kylelemons/godebug` to `go.mod`.
- **Deliberately excluded**: reconcile/workqueue/API-latency/webhook-request/leader-election metrics (provided by controller-runtime and client-go), OpenTelemetry metrics and tracing, and any per-request latency histograms for the git webhook.
- **Docs**: a metrics reference section (names, types, labels, example PromQL/alerts) under `docs/`.
