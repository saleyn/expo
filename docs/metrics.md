# Metrics

The controller serves its metrics on the manager's metrics endpoint. That is
the same endpoint the `ServiceMonitor` in `config/prometheus/` already scrapes,
so the `expo_` series below need no new port or scrape configuration.

This page lists the `expo_` metrics. For reconcile, API-call, workqueue and
webhook-request health, use the metrics that controller-runtime and client-go
already export. They are listed at the end.

## Expo metrics

### Fleet state

These gauges are read from the manager cache on each scrape. A scrape makes no
API-server request. A deleted Experiment leaves no series behind.

Only the elected manager replica exports them. Standby replicas export none, so
each Experiment has one series however many replicas run, and a query that
counts Experiments needs no deduplication. After a failover the new leader
takes over the series.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `expo_experiment_info` | gauge | `experiment`, `namespace`, `branch`, `workload`, `traffic`, `phase`, `group` | One series per Experiment, always `1`. Count and group Experiments with it. `group` is the `experimentGroup` of the Experiment, empty when it has none. Join on it to map each experiment to its group. |
| `expo_experiment_condition` | gauge | `experiment`, `namespace`, `type`, `status` | One series per status condition, always `1`. `status` is `true`, `false` or `unknown`. A disabled Experiment keeps the conditions of its last enabled pass. |
| `expo_experiment_condition_reason` | gauge | `experiment`, `namespace`, `type`, `status`, `reason` | One series per status condition, always `1`, with the reason the controller set for it, such as `NoMatchingIngress`. The reason is one of a fixed set of values, so it does not add series per experiment. Use it to explain a failing condition, for example `expo_experiment_condition_reason{status="false"}`. The full message is on the Experiment's `status.conditions`. |
| `expo_experiment_created_timestamp_seconds` | gauge | `experiment`, `namespace` | Creation time of the Experiment, in Unix seconds. It does not change for the Experiment's life, so use it to rank Experiments by age, for example in a Grafana `topk`. |
| `expo_experiment_traffic_percent` | gauge | `experiment`, `namespace` | Traffic share a `split` Experiment serves, from 0 to 100. With `router: external`, it is the share that Expo published. Only `split` Experiments have this series. |
| `expo_experiment_pods_ready` | gauge | `experiment`, `namespace` | Ready pods of the workload, from `status.podsReady`, which the controller sets. Absent while the experiment is disabled. |
| `expo_experiment_pods_desired` | gauge | `experiment`, `namespace` | Desired pods of the workload, from `status.podsReady`. |

A series is omitted, not set to zero, when its source is not set yet. For
example, `expo_experiment_traffic_percent` is missing until `status.trafficServing`
is written.

### Lifecycle and webhooks

These counters rise only at the action they count, not on each reconcile.

Each replica keeps its own counts. TTL disables happen on the leader, while
webhook and admission requests, and the disables that webhooks cause, happen on
whichever replica the Service picks. Sum the counters across pods, as the example queries below do, rather than
reading one pod.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `expo_experiment_auto_disables_total` | counter | `reason`, `provider` | Experiments the controller disabled. `reason` is `ttl`, `merge` or `branch_delete`. |
| `expo_git_webhook_events_total` | counter | `provider`, `result` | Git webhook requests, one increment each. `provider` is `github`, `gitlab` or `gitea`. |
| `expo_admission_reviews_total` | counter | `result`, `reason` | Experiment admission reviews, one increment each. |
| `expo_traffic_backend_info` | gauge | `backend` | Traffic backend in effect, set once at startup. Always `1`. It is the backend of the cluster, so it is never `external`. |

`expo_build_info` is exported as well. It is a gauge that is always `1`, and its
`version` label holds the version of the manager.

#### Auto-disable reasons

- `ttl`: the TTL expired. This series has no `provider` label, so it is empty.
- `merge`: a pull request or merge request was merged and the Experiment has
  `disableOnMerge: true`. One that is closed without merging does not count.
- `branch_delete`: a push deleted the branch the Experiment runs.

An Experiment that is already disabled does not count again. The `provider`
label is `unknown` when the handler does not know the sender.

#### Webhook results

| `result` | Meaning |
|---|---|
| `accepted` | Authenticated and handled. |
| `rejected_signature` | Failed authentication. This includes a provider whose secret is not set, which rejects every request. |
| `rejected_parse` | The body is not the JSON the event type needs. |
| `ignored` | Authenticated, but with no handler, an event type the controller does not act on, or a Gitea delete event for a tag. |
| `error` | The body could not be read or was over 25 MiB, other requests used up the memory for bodies, or the handler failed. |

Requests with a method other than `POST` are not counted. They are not webhook
deliveries.

#### Admission reasons

| `result` | `reason` | Meaning |
|---|---|---|
| `allowed` | `none` | The Experiment passed every check, or the update needs none: the experiment is being deleted, its spec is unchanged, or the update only disables it. |
| `denied` | `name` | The name does not start with `experiment-dyn-`, or, on create, is longer than 59 characters (52 for a StatefulSet). |
| `denied` | `traffic_mode` | The traffic mode is not `none` or `split`. |
| `denied` | `traffic_prereq` | A `split` Experiment has no `host`. |
| `denied` | `unsupported_field` | A split field is not supported by the active traffic backend, `experimentGroup` is set without `--group-edge-isolation`, `baselineSelector` is not a valid label selector, a field cannot be combined with `router: external`, or an experiment named `production` sets `selectByHeader`. |
| `denied` | `policy` | `spec.image` is outside `--allowed-image-registries`, or `trafficPercent` is above `--max-traffic-percent`. |
| `denied` | `ttl` | `spec.ttl` is not a positive duration. |
| `denied` | `workload_type` | The workload type is not `Deployment` or `StatefulSet`. |
| `denied` | `cluster` | A `targetClusters` entry is not a configured cluster name. |
| `denied` | `unmarshal` | The object could not be decoded, so no other check ran. |

A review can fail several checks. Its `reason` is the first check that failed,
in the order above.

## Propagation coverage (emitted by the app or the mesh)

An Experiment with an `experimentGroup` shares a membership tag with the other
experiments in its group. The tag reaches a service only if the service
propagates the carrier. Expo cannot see a service's inbound requests, so it does
not emit this signal. The data plane or the application emits it.

Emit one counter per service that has a variant, counting the requests it
handles:

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `expo_group_requests_total` | counter | `group`, `service`, `tagged` | Requests a service handled. `tagged` is `true` when the group tag was present on the request, and `false` otherwise. |

The `group` label matches the `group` label of `expo_experiment_info`. Use it to
find which experiments a group covers. A group can hold several experiments, one
per service, so aggregate by `group` on both sides of a join. A mesh that exports Prometheus request metrics, such as Istio,
can label its series by the promoted `x-expo-group` header. Otherwise the
application's Prometheus client increments the counter.

Coverage of a hop is the tagged traffic it receives relative to the tagged
traffic of the hop before it. A hop that drops the carrier stops receiving
tagged requests, so its share falls.

Share of tagged traffic reaching a downstream service, relative to its upstream:

```promql
sum by (group) (rate(expo_group_requests_total{service="checkout-api",tagged="true"}[5m]))
  /
sum by (group) (rate(expo_group_requests_total{service="cart-api",tagged="true"}[5m]))
```

A ratio that stays well below 1 for a group means the hop between the two
services is not propagating the carrier.

## Example PromQL

Failed Experiments:

```promql
count(expo_experiment_info{phase="Failed"})
```

Auto-disables per hour, by reason. The counter has no namespace label: it
counts disables across the whole cluster.

```promql
sum by (reason) (increase(expo_experiment_auto_disables_total[1h]))
```

Git webhook signature rejections in the last 15 minutes:

```promql
sum by (provider) (increase(expo_git_webhook_events_total{result="rejected_signature"}[15m]))
```

Alert on a sustained rate of signature rejections, which usually means a
misconfigured secret or an attacker probing the endpoint:

```yaml
- alert: ExpoWebhookSignatureRejections
  expr: sum by (provider) (rate(expo_git_webhook_events_total{result="rejected_signature"}[10m])) > 0
  for: 10m
  labels:
    severity: warning
  annotations:
    summary: "Git webhook requests from {{ $labels.provider }} fail authentication"
```

Experiments whose traffic routing is refused:

```promql
expo_experiment_condition{type="TrafficRouted", status="false"}
  unless on (namespace, experiment) expo_experiment_info{phase="Disabled"}
```

Experiments that ended while someone else had changed the production route, so that
[not all of it was put back](howto-gateway-backend.md#when-something-was-not-put-back):

```promql
expo_experiment_condition{type="RestoreSkipped", status="true"}
```

Running experiments whose pods do not all run the current spec:

```promql
expo_experiment_condition{type="Ready", status="false"}
  and on (namespace, experiment) expo_experiment_info{phase="Running"}
```

Denied Experiment admissions by reason:

```promql
sum by (reason) (increase(expo_admission_reviews_total{result="denied"}[1h]))
```

The alerting rules are examples. The chart and kustomize install do not ship
`PrometheusRule` objects. Add them in your own monitoring setup.

## Upstream metrics

Use these names for controller health. Expo does not duplicate them.

| Question | Metric |
|---|---|
| Reconcile errors and rate | `controller_runtime_reconcile_errors_total`, `controller_runtime_reconcile_total` |
| Reconcile latency | `controller_runtime_reconcile_time_seconds` |
| Work queue backlog | `workqueue_depth`, `workqueue_queue_duration_seconds` |
| API-server call latency | `rest_client_request_duration_seconds` |
| Webhook request counts by HTTP code | `controller_runtime_webhook_requests_total` |
| Leader election | `leader_election_master_status` |

## Limits

- The fleet-state collector lists every Experiment on each scrape. Its cost
  grows with the number of Experiments, and it does not call the API server.
- The `branch` label is the only label that varies widely. It has one value per
  Experiment.
- The pod gauges show the workload's counts as of the last reconcile, so they
  can lag the workload by one reconcile.
