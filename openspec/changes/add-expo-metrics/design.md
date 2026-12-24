# Design

## Context

See proposal.md - Why. Expo already wires a controller-runtime metrics server (`cmd/main.go`: `metrics-bind-address`, secure/TLS) and ships a `ServiceMonitor` (`config/prometheus/monitor.yaml`), and it already registers one custom metric, `buildInfo`, on `metrics.Registry`. controller-runtime and client-go already export reconcile throughput/errors/latency, workqueue depth/latency, `rest_client_request_duration_seconds` (API-call latency), webhook request counts, leader election, and Go/process metrics. The gap is purely domain state and events. Relevant emission points already exist: `handleTTLExpiration` (`internal/controller/experiment_controller.go`), the merge/branch-delete disables in `internal/webhook/handler.go`, the per-provider signature check in `internal/webhook/server.go#authorize`, and `ValidateExperiment` in `internal/webhook/admission.go`. Experiments are the primary watched type, so they are in the manager cache and can be listed cheaply.

## Goals / Non-Goals

**Goals:**
- A small domain metric set on the existing registry/endpoint, no new infra.
- State metrics that cannot leak stale series or load the API server.
- Counters that count real transitions, immune to the level-triggered reconcile loop re-counting.

**Non-Goals:**
- No reconcile/workqueue/API-latency/webhook-request/leader-election metrics (already provided upstream; reimplementing them is duplication).
- No OpenTelemetry, metrics or tracing, in this change. Tracing a git-webhook → reconcile → traffic-edit flow is a separate future proposal.
- No CRD or experiment-file change, and no new flag (metrics are always on when the endpoint is enabled).
- No alerting rules shipped; the docs give example PromQL but `PrometheusRule` objects are left to operators.

## Decisions

**1. State via one custom `prometheus.Collector`, not per-reconcile `Set`.**
An `ExperimentCollector` implements `Collect` by listing Experiments from the manager cache (a `client.Reader` backed by the informer) and emitting `expo_experiment_info`, `_condition`, `_traffic_percent`, `_pods_ready`, and `_pods_desired` for each. Registered with `metrics.Registry.MustRegister` next to `buildInfo`. *Why:* scrape-time collection makes deletions disappear for free (no `DeleteLabelValues` bookkeeping), bounds cardinality to the live experiment count, and reads the cache, not the API server. *Alternative rejected:* `GaugeVec.With(...).Set(...)` inside `Reconcile` — leaks series for deleted experiments and needs manual cleanup keyed on finalizers.

**2. Counters only for discrete actions, at the action.**
`expo_experiment_auto_disables_total{reason,provider}` is incremented inside the branch that performs the disable (TTL in the controller; merge/branch-delete in the webhook handler), each guarded by the same condition that performs the one-time state transition, so a re-reconcile of an already-disabled experiment does not re-count. Git-webhook and admission counters live in the HTTP handlers, which run once per request. *Why:* a counter incremented from level-triggered reconcile state would over-count; action sites are naturally edge-triggered. A merge or branch-delete event for an experiment that is already disabled changes nothing, so it adds no increment. The `ttl` series has an empty `provider` label, because a TTL expiry has no git provider.

**3. Reuse the status conditions as the error channel.**
Rather than a counter per failure kind (host conflict, no-route, etc.), failures surface through `expo_experiment_condition{type,status}`, mirroring the `metav1.Condition`s the controller already sets. *Why:* keeps error reasons out of label values (bounded cardinality), reuses existing truth, and lets operators alert on `TrafficRouted="false"` generically. The human-readable reason stays in the condition message on the CR, not in a metric.

**4. Label hygiene.**
Labels are identifiers (`experiment`, `namespace`, `branch`) and closed enums (`phase`, `traffic`, condition `type`/`status`, `reason`, `provider`, `result`, `backend`). No message, SHA, URL, or free-form value is ever a label. `expo_experiment_info` follows the kube-state-metrics "info" pattern (value always `1`, facts in labels) so PromQL can join/group on it.

**5. Backend metric now, backend counters with the backend change.**
`expo_traffic_backend_info{backend}` is set once at startup from the effective backend (today always `nginx`). The backend-specific counter `expo_traffic_route_reapplies_total` (gateway drift re-applied) is owned by the `observability` capability but implemented in `add-pluggable-traffic-backend`, so this change carries no dependency on that one.

**6. The reconciler writes `status.podsReady`.** After it applies the workload, the reconciler reads the owned Deployment or StatefulSet from the cache and sets `status.podsReady` to `ready/desired`: ready replicas from the workload status, desired from its spec (a Deployment without `spec.replicas` counts one). *Why:* the readiness gauges read `status.podsReady`, and nothing else in the controller wrote it. The workload is already watched through `Owns`, so the value stays current without new informers or API calls. While the workload is not in the cache, the previous value is kept.

**7. Metric definitions live in `internal/metrics`.** The counters and gauges are in `internal/metrics`, not `internal/controller`. `internal/webhook` increments them, and its tests import `internal/controller`, so `internal/webhook` importing `internal/controller` would create an import cycle. The fleet-state collector stays in `internal/controller`, because it reads Experiments through the manager cache.

## Risks / Trade-offs

- **Collector list on every scrape** → cache-backed list is in-memory and bounded by experiment count; acceptable at normal scrape intervals. If an operator runs thousands of experiments and scrapes aggressively, the list cost is still O(experiments) with no API calls.
- **`expo_experiment_info` cardinality grows with experiments** → bounded by the live count and self-cleaning on delete; the `branch` label is the only moderately-wide dimension and is still one-per-experiment.
- **Parsing readiness/percent from status strings** (`PodsReady` `"r/d"`, `TrafficServing` `"n%"`) → the collector reads the status fields, which the reconciler computes (Decision 6); if a field is unset it emits no series for that experiment rather than a zero, avoiding misleading data.
- **Duplication risk with upstream metrics** → scope explicitly excludes anything controller-runtime/client-go already provides; the docs point operators at those names instead.

## Migration Plan

Additive and always-on when the metrics endpoint is enabled; no flag, no rollout steps. Operators get new `expo_*` series on the next scrape after upgrade. Rollback is removing the registrations; no state or CRD migration is involved.
