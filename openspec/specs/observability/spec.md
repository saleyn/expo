# observability Specification

## Purpose

Defines the Prometheus metrics Expo exposes about experiments, their lifecycle,
and its webhooks, so operators can monitor and alert on experiment fleets using
the metrics endpoint the controller already serves.

## Requirements

### Requirement: Metrics are served on the existing endpoint

The controller SHALL expose all Expo metrics on the controller-runtime metrics
registry it already serves, under the `expo_` name prefix. It SHALL NOT open a
new port or require new scrape configuration, so the existing `ServiceMonitor`
collects them.

#### Scenario: Expo metrics appear on the metrics endpoint
- **WHEN** the metrics endpoint is scraped
- **THEN** the response includes `expo_`-prefixed series alongside the
  controller-runtime and Go runtime metrics
- **AND** no additional port or scrape target is required

### Requirement: Metric collection is cache-backed and bounded

State metrics SHALL be produced by listing Experiments from the manager cache at
scrape time, not by querying the API server, so scraping adds no API-server
load. Metric labels SHALL use only bounded values (identifiers and closed
enumerations); error messages, commit SHAs, and other unbounded values SHALL NOT
be used as label values. When the manager runs more than one replica, only the
elected replica SHALL export the state metrics, so each Experiment has one
series.

#### Scenario: Only the leader exports fleet state
- **WHEN** the manager runs two replicas and both are scraped
- **THEN** the elected replica exports the expo_experiment_* gauges and the
  standby exports none

#### Scenario: Scraping does not read from the API server
- **WHEN** the metrics endpoint is scraped repeatedly
- **THEN** no per-scrape read is issued to the API server for experiment state

#### Scenario: Deleted experiments leave no stale series
- **WHEN** an Experiment is deleted and the endpoint is scraped afterward
- **THEN** no `expo_experiment_*` series for that experiment is present

### Requirement: Experiment fleet inventory gauge

The controller SHALL expose `expo_experiment_info` as a gauge valued `1`, with
one series per Experiment carrying its identifying dimensions as labels
(`experiment`, `namespace`, `branch`, `workload`, `traffic`, `phase`). This lets
operators count and group experiments in queries.

#### Scenario: One info series per experiment
- **WHEN** three Experiments exist with phases `Running`, `Running`, `Failed`
- **THEN** `expo_experiment_info` has three series each valued `1`
- **AND** `count(expo_experiment_info{phase="Running"})` is `2`

### Requirement: Experiment condition gauge

The controller SHALL expose `expo_experiment_condition` as a gauge valued `1`,
with one series per Experiment and status condition type, carrying the condition
`type` and its `status` (`true`, `false`, or `unknown`) as labels. This surfaces
failures such as a refused traffic share without putting messages in labels.

#### Scenario: Traffic conflict is observable as a condition
- **WHEN** an Experiment is refused because its host would exceed the traffic
  budget, setting `TrafficRouted=False`
- **THEN** `expo_experiment_condition{type="TrafficRouted",status="false"}` for
  that experiment is valued `1`

### Requirement: Experiment condition reason gauge

The controller SHALL expose `expo_experiment_condition_reason` as a gauge valued
`1`, with one series per Experiment and status condition, carrying the
condition's `type`, `status` and `reason` as labels. The reason is one of the
fixed values the controller sets, so it SHALL NOT carry messages, and the
series count SHALL NOT depend on the reason. `expo_experiment_condition` is
unchanged.

#### Scenario: Failing routing shows its reason
- **WHEN** an Experiment is rejected because no production Ingress serves its
  host, setting `TrafficRouted=False` with reason `NoMatchingIngress`
- **THEN** `expo_experiment_condition_reason{type="TrafficRouted",status="false",reason="NoMatchingIngress"}`
  for that experiment is valued `1`

### Requirement: Experiment creation time gauge

The controller SHALL expose `expo_experiment_created_timestamp_seconds` as a
gauge giving the Experiment's creation time in Unix seconds, with one series per
Experiment carrying its `experiment` and `namespace` labels. The value SHALL NOT
change while the Experiment exists, so dashboards can rank Experiments by it.

#### Scenario: Creation time is stable
- **WHEN** an Experiment is created at `2026-12-28T10:00:00Z`
- **THEN** `expo_experiment_created_timestamp_seconds` for that experiment is
  valued `1798452000`, on every scrape until the Experiment is deleted

### Requirement: Traffic split gauge

The controller SHALL expose `expo_experiment_traffic_percent` as a gauge giving
the traffic share applied to a `split` experiment, from `0` to `100`. It SHALL
emit a series only for experiments in `split` mode.

#### Scenario: Split percentage is exposed
- **WHEN** a `split` Experiment serves `trafficPercent: 10`
- **THEN** `expo_experiment_traffic_percent` for that experiment is `10`

#### Scenario: Non-split experiments have no percentage series
- **WHEN** an Experiment is in `none` or `all` mode
- **THEN** no `expo_experiment_traffic_percent` series exists for it

### Requirement: Pod readiness gauges

The controller SHALL expose `expo_experiment_pods_ready` and
`expo_experiment_pods_desired` as gauges giving the ready and desired pod counts
for each Experiment, so operators can see whether experiment pods are passing
readiness before receiving traffic. The controller SHALL write `status.podsReady`
as `ready/desired` from the owned workload, which is the source of these gauges.

#### Scenario: Readiness counts are exposed
- **WHEN** an Experiment reports 1 of 2 pods ready
- **THEN** `expo_experiment_pods_ready` is `1` and `expo_experiment_pods_desired`
  is `2` for that experiment

### Requirement: Lifecycle auto-disable counter

The controller SHALL expose `expo_experiment_auto_disables_total` as a counter,
labeled by `reason` (`ttl`, `merge`, or `branch_delete`) and `provider`,
incremented once each time the controller automatically disables an Experiment.
It SHALL be incremented at the disabling action, not on every reconcile, and not
when the Experiment is already disabled. The `ttl` reason has no git provider, so
its `provider` label is empty.

#### Scenario: TTL expiry increments the counter
- **WHEN** an Experiment is auto-disabled because its TTL expired
- **THEN** `expo_experiment_auto_disables_total{reason="ttl"}` increases by 1
- **AND** a later reconcile of the already-disabled Experiment does not increase
  it again

#### Scenario: Branch merge increments the counter
- **WHEN** a git webhook reports a merge and the controller disables an
  Experiment with `disableOnMerge`
- **THEN** `expo_experiment_auto_disables_total{reason="merge"}` increases by 1

### Requirement: Git webhook event counter

The controller SHALL expose `expo_git_webhook_events_total` as a counter labeled
by `provider` and `result` (`accepted`, `rejected_signature`, `rejected_parse`,
`ignored`, `error`), incremented once per received webhook request. Signature
rejections SHALL be counted distinctly so operators can alert on them.

#### Scenario: A valid push is counted as accepted
- **WHEN** a correctly signed GitHub push webhook is received
- **THEN** `expo_git_webhook_events_total{provider="github",result="accepted"}`
  increases by 1

#### Scenario: A bad signature is counted distinctly
- **WHEN** a webhook arrives with an invalid signature
- **THEN** `expo_git_webhook_events_total{result="rejected_signature"}` increases
  by 1

#### Scenario: Other outcomes map to their result
- **WHEN** a provider has no secret configured, or its signature is invalid
- **THEN** the request counts as `rejected_signature`
- **WHEN** the body is not the JSON its event type needs
- **THEN** the request counts as `rejected_parse`
- **WHEN** the body cannot be read, or the handler fails
- **THEN** the request counts as `error`
- **WHEN** no handler is registered, or the event type is not acted on
- **THEN** the request counts as `ignored`
- **WHEN** a request uses a method other than POST
- **THEN** no increment is made, because the request is not a webhook delivery

### Requirement: Admission review counter

The controller SHALL expose `expo_admission_reviews_total` as a counter labeled
by `result` (`allowed` or `denied`) and `reason`, incremented once per admission
review. The `reason` is drawn from the validator's fixed set of checks, so
operators get the domain reason for a denial beyond the generic webhook request
count.

#### Scenario: A rejected experiment is counted by reason
- **WHEN** an Experiment is denied because its traffic-mode prerequisites are
  missing
- **THEN** `expo_admission_reviews_total{result="denied",reason="traffic_prereq"}`
  increases by 1

#### Scenario: The reason is the first failing check
- **WHEN** a review fails several checks
- **THEN** `reason` is the first failing check, in this order: `name`,
  `traffic_mode`, `traffic_prereq`, `unsupported_field`, `workload_type`,
  `cluster`

#### Scenario: Allowed and undecodable reviews
- **WHEN** an Experiment passes every check
- **THEN** `expo_admission_reviews_total{result="allowed",reason="none"}`
  increases by 1
- **WHEN** the object cannot be decoded
- **THEN** `expo_admission_reviews_total{result="denied",reason="unmarshal"}`
  increases by 1

### Requirement: Resolved traffic backend gauge

The controller SHALL expose `expo_traffic_backend_info` as a gauge valued `1`
with a `backend` label giving the traffic backend in effect, set once at startup.

#### Scenario: Backend is observable
- **WHEN** the controller runs with the default backend
- **THEN** `expo_traffic_backend_info{backend="nginx"}` is `1`
