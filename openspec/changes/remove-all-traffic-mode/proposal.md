# Proposal

## Why

`traffic: all` puts experiment pods into the production Service's endpoint pool.
Their share of user traffic is set by replica counts, not by a percentage, so it
can reach half of production without a check. It is also the only traffic mode
the per-host budget does not count. A `split` experiment with an explicit
`trafficPercent` gives the same kind of share, is checked against the budget,
and can be pinned with `match`. The project has no active users yet, so the mode
can be removed without a migration period.

## What Changes

- **BREAKING**: `traffic` accepts only `none` and `split`. `all` is removed from
  the API enum, so existing manifests that use it are rejected by the API
  server.
- **BREAKING**: the controller no longer adds baseline labels to experiment
  pods, and no longer puts them in a production Service pool. The baseline
  selector is still used to copy the pod template.
- The controller no longer reconciles `all` experiments every 30 seconds to
  check their baseline pods, and no longer reports `BaselineSelectorError` for
  them.
- `synced` mode renders no `all` Service. Its `traffic` values are `none` and
  `split`.
- The `exp` CLI, Helm chart, examples, Grafana dashboard and documentation no
  longer offer or describe `all`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `traffic-routing`: removes the `all` requirement and its scenarios, and the
  `all` references in the mode, readiness and outbound-traffic requirements.
- `experiment-crd`: the `traffic` enum drops `all`, and the validation rules
  that name it change.
- `experiment-controller-core`: removes the all-mode recheck requirement and the
  `all` baseline scenario, and the traffic-mode validation rule.
- `synced-mode`: removes the `all` scenario from the traffic requirement.
- `observability`: the `expo_experiment_traffic_percent` scenario covers `none`
  only, and no longer names `all`.

## Impact

- **API and webhook:** `api/v1/experiment_types.go` enum and markers; the
  admission check in `internal/webhook/admission.go` rejects `all` with a
  message that names `split`.
- **Controller:** `internal/controller/baseline.go` (`podTemplateLabels` and the
  baseline label copy), `internal/controller/experiment_controller.go` (`all`
  branches and the 30-second recheck), and the matching tests.
- **Generated files:** CRD and RBAC manifests are regenerated with `make
  manifests`; no generated file is edited by hand.
- **CLI, chart, docs:** `cmd/exp` (`create`, `lint`, constants), the chart
  templates and test data, `examples/`, `docs/`, and the Grafana dashboard.
- **Not affected:** the `split` budget, the `match` pinning, and the
  sticky-sides work, which is a separate change.
