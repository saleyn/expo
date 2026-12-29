# Tasks

## 1. API and webhook

- [x] 1.1 Remove `all` from the `TrafficMode` enum and its kubebuilder marker,
  regenerate with `make manifests generate`, and verify `config/crd/bases` lists
  only `none` and `split`
- [x] 1.2 Make the admission webhook reject `traffic: all` with "traffic must be
  'none' or 'split'", and verify the `internal/webhook` tests cover that message
  and still pass
- [x] 1.3 Update the `api/v1` tests that accept `all`, and verify `go test
  ./api/...` passes

## 2. Controller

- [x] 2.1 Remove the baseline-label copy in `podTemplateLabels` and every
  `TrafficModeAll` branch in `internal/controller`, and verify the package
  builds and `go vet` is clean
- [x] 2.2 Remove the 30-second recheck for `all` experiments, and verify no
  `all` path remains in the reconciler
- [x] 2.3 Make the withdraw behavior split-only, and verify the envtest
  scenarios "Baseline pods disappear under a running split experiment" and "A
  split experiment's spec becomes invalid" pass
- [x] 2.4 Update the controller tests that used `all`, and verify `make test`
  passes with coverage for the changed lines at or above the project target

## 3. Synced mode and chart

- [x] 3.1 Remove the `all` branches from
  `charts/expo-experiments/templates/dynamic.yaml` and `synced.yaml`, and from
  the chart test data, and verify `make controller-chart-check` passes
- [x] 3.2 Render a synced experiment with `traffic: all` and verify the render
  fails with an error that names `none` and `split`

## 4. CLI

- [x] 4.1 Remove `all` from `cmd/exp` create, lint and constants, and verify
  `expo lint` rejects `all`
- [x] 4.2 Update the `cmd/exp` tests that used `all`, and verify `go test
  ./cmd/...` passes

## 5. Observability

- [x] 5.1 Remove `all` from the Grafana dashboard queries and panels, and verify
  `config/grafana/dashboard.json` parses and has no `all` traffic filter
- [x] 5.2 Update the metrics tests for experiments without a percentage series,
  and verify `go test ./internal/controller -run Metrics` passes

## 6. Examples and documentation

- [x] 6.1 Convert `examples/apply/shared-pool.yaml` and
  `examples/experiments/shared-pool-experiment.yaml` to `split`, or remove them,
  and verify each remaining example passes `expo lint`
- [x] 6.2 Remove `all` from `docs/api.md`, `docs/examples.md`,
  `docs/experiment-file.md`, `docs/howto-canary.md`, `docs/best-practices.md`,
  `docs/troubleshooting.md` and `docs/helm-values-schema.md`, and verify the
  docs link check passes
- [x] 6.3 After archive, edit the Purpose line of
  `openspec/specs/traffic-routing/spec.md` so it names only `none` and `split`,
  and verify `openspec validate --specs --strict` reports no new warning

## 7. Integration

- [x] 7.1 Run `make test-k3d` and verify the end-to-end suite passes with `all`
  removed from every spec
- [x] 7.2 Run `make lint` and verify it reports no issues
