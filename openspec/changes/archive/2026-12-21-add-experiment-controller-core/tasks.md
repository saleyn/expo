# Tasks

## 1. Project Setup and Scaffolding

- [x] 1.1 Initialize kubebuilder project with `kubebuilder init` and verify
  project structure is created with go.mod, Makefile, and config/ directory
- [x] 1.2 Run `kubebuilder create api --group experimental --version v1 --kind
  Experiment` and verify CRD scaffold is generated

## 2. CRD Schema Definition and Validation

- [x] 2.1 Define Experiment CRD fields (spec and status) in
  `api/v1/experiment_types.go` and verify struct compiles with proper tags
  (kubebuilder markers for validation)
- [x] 2.2 Add required field validation markers: `branch` and `workloadType`
  required, `trafficPercent` 0-100, `traffic` enum, `ttl` valid duration format
- [x] 2.3 Generate CRD manifest with `make manifests` and verify
  `config/crd/bases/experimental.k8s.io_experiments.yaml` contains all
  validation rules
- [x] 2.4 Write CRD validation unit tests covering valid and invalid Experiment
  specs and verify all tests pass

## 3. Core Reconciliation Loop

- [x] 3.1 Implement the `Reconcile()` method stub in
  `controllers/experiment_controller.go` that logs experiment reconciliation and
  verify controller starts without errors
- [x] 3.2 Implement Deployment reconciliation: create/update Deployment named
  `experiment-<name>` with spec fields (replicas, image, labels) and verify
  reconciliation test creates Deployment correctly
- [x] 3.3 Implement StatefulSet reconciliation: create/update StatefulSet named
  `experiment-<name>` with ordinal pod naming and verify reconciliation test
  creates StatefulSet correctly
- [x] 3.4 Implement pod template derivation from `baselineSelector`: query
  production pods, copy template spec to experiment workload, and verify
  integration test shows experiment inherits production template

## 4. Configuration Management (ConfigMap)

- [x] 4.1 Implement ConfigMap creation: when Experiment specifies `config`,
  create ConfigMap named `experiment-<name>-config` with the data and verify
  reconciliation test creates ConfigMap
- [x] 4.2 Implement ConfigMap mounting to experiment pods as environment
  variables or volumes and verify integration test shows experiment pod has
  correct environment
- [x] 4.3 Document configuration override patterns (replace vs merge with
  production config) in design comments and verify documentation is clear

## 5. Traffic Routing: `none` Mode (Default)

- [x] 5.1 Implement `traffic: none` logic: add label `experiment: "true"` to
  experiment pods and verify they are excluded from production Service selector
  by checking endpoint list
- [x] 5.2 Implement reconciliation gating: when experiment is disabled or
  deleted, all associated resources are removed together and verify no orphaned
  resources remain

## 6. Traffic Routing: `split` Mode (Canary)

- [x] 6.1 Implement Service creation for `traffic: split`: create Service named
  `experiment-<name>-svc` that selects experiment pods and verify service
  endpoints contain experiment pod IPs
- [x] 6.2 Implement canary Ingress creation for `traffic: split`: create Ingress
  with NGINX canary annotations and weight set to `trafficPercent` and verify
  integration test shows weighted routing
- [x] 6.3 Implement conflict detection: when creating `split` mode experiment,
  check if another experiment already has canary on the same host, and reject
  with status.Failed if conflict exists
- [x] 6.4 Write integration test for canary traffic routing with two services
  and verify traffic is split by percentage and can be adjusted live

## 7. Traffic Routing: `all` Mode (Shared Pool)

- [x] 7.1 Implement `traffic: all` logic: modify production Service selector to
  include experiment pods (add experiment pod IPs to endpoints dynamically) and
  verify experiment pods appear in production Service endpoint list
- [x] 7.2 Write integration test verifying traffic load-balancing across
  production and experiment pods and verify traffic is split proportionally

## 8. TTL and Automatic Cleanup

- [x] 8.1 Implement TTL tracking: store creation time in Experiment status,
  implement timer logic to auto-disable experiment when TTL expires and verify
  experiment is auto-disabled after specified duration
- [x] 8.2 Implement cleanup reconciliation: when experiment is disabled via TTL
  (or manually set `enabled: false`), all resources (Deployment/StatefulSet,
  ConfigMap, Service, Ingress) are removed in single reconciliation
- [x] 8.3 Write test verifying orphaned resources do not remain after experiment
  TTL expiry and verify no dangling ConfigMaps, Services, or Ingresses

## 9. Validation, Error Handling, and Cluster Targeting

- [x] 9.1 Implement cluster targeting: read cluster name from environment
  variable or ConfigMap, skip reconciliation if Experiment.spec.targetClusters
  does not include current cluster and verify controller does not create
  resources on non-target clusters
- [x] 9.2 Implement cluster name validation: add CI check to validate all
  cluster names in test Experiment specs against known list and verify check
  catches typos
- [x] 9.3 Implement comprehensive error reporting: on reconciliation failure
  (e.g., canary conflict, permission error), set Experiment status.phase=Failed
  and status.message with actionable error text and verify user sees clear error
  messages

## 10. Git Webhook Integration for Auto-Deletion

- [x] 10.1 Add git webhook configuration to Experiment CRD: new optional fields
  `gitWebhookSecret` (for HMAC signature verification) and `gitProvider`
  (github, gitlab, gitea, etc.) and verify CRD schema change is valid
- [x] 10.2 Implement webhook receiver: HTTP endpoint that accepts GitHub/GitLab
  push/merge events, verifies HMAC signatures, and queues reconciliation events
  and verify webhook server starts and handles requests
- [x] 10.3 Implement branch deletion detection: when webhook receives branch
  deletion event, find all Experiments matching that branch and set `enabled:
  false` to trigger cleanup and verify experiments are disabled when branch is
  deleted
- [x] 10.4 Implement branch merge detection: when webhook receives merge/PR
  closed event, optionally disable experiment (configurable via
  `disableOnMerge` field) and verify experiments can be auto-disabled on merge
- [x] 10.5 Implement branch name to experiment name mapping: match branch name
  with Experiment spec.branch field (handle name transformations: slashes to
  dashes, case sensitivity) and verify mapping correctly finds matching experiments
- [x] 10.6 Write unit tests for webhook signature verification, branch event
  parsing, and branch-to-experiment matching and verify tests cover valid and
  forged signatures
- [x] 10.7 Write integration test: simulate GitHub webhook for branch deletion,
  verify controller receives event and disables matching Experiment, verify
  cleanup occurs and verify end-to-end webhook flow works

## 11. Status Subresource and Conditions

- [x] 11.1 Implement Experiment status subresource: phase (Pending, Running,
  Disabled, Failed), podsReady, trafficServing, conditions, observedGeneration
  and verify status is updated during reconciliation
- [x] 11.2 Implement condition updates: add conditions like Reconciling,
  ConfigValid, TrafficRouted and verify conditions reflect reconciliation state
- [x] 11.3 Write integration test verifying status updates correctly as pods
  reconcile and transitions through phases and verify status.podsReady reflects
  actual pod readiness

## 12. Testing: Unit and Integration Tests

- [x] 12.1 Write unit tests for CRD validation, field parsing, and TTL logic and
  verify test coverage exceeds 70% for core logic
- [x] 12.2 Write integration tests for Deployment creation, StatefulSet
  creation, ConfigMap mounting, and traffic modes and verify all integration
  tests pass against test cluster
- [x] 12.3 Write end-to-end scenario test: create experiment, verify pods run,
  adjust traffic, disable experiment, verify cleanup and verify scenario test
  passes

## 13. RBAC and Permissions

- [x] 13.1 Generate RBAC manifests with `make manifests` defining controller
  permissions (get, list, watch Experiments; get, list,
  watch/create/update/patch Deployments, StatefulSets, Services, Ingresses,
  ConfigMaps) and verify RBAC manifest is generated
- [x] 13.2 Add webhook RBAC: allow controller to listen on webhook port and
  handle external requests and verify webhook has minimal required permissions
- [x] 13.3 Test controller with minimal RBAC permissions and verify controller
  functions correctly with least-privilege permissions

## 14. Documentation and Examples

- [x] 14.1 Create API documentation in `docs/api.md` describing Experiment CRD
  fields, traffic modes, TTL, and git webhook configuration and verify
  documentation matches spec.md requirements
- [x] 14.2 Write example Experiment YAML files for common patterns: `traffic:
  none` (validation), `traffic: split` (manual canary), `traffic: all` (shared
  pool) and verify examples are valid and representative
- [x] 14.3 Document git webhook setup for GitHub/GitLab including: creating
  webhooks, configuring secrets, setting event types, and troubleshooting and
  verify documentation is clear for new users
- [x] 14.4 Document best practices for teams (feature flags, staging databases,
  ConfigMap usage, branch naming conventions) and verify documentation is clear
  for new users
- [x] 14.5 Create troubleshooting guide covering common issues (cluster name
  typos, conflicting canaries, cleanup failures, webhook signature failures) and
  verify guide provides actionable solutions
- [x] 14.6 Create quick-start guide `docs/quick-start.md` with step-by-step
  instructions for developers: (1) add experiment to experiments/ directory, (2)
  commit and push, (3) GitOps deploys, (4) validate pods and traffic, (5) adjust
  traffic or cleanup and verify guide is clear for first-time users
- [x] 14.7 Create example repo structure in `examples/experiment-repo/` showing:
  `experiments/config/defaults.yaml`, `experiments/checkout-v2.yaml`,
  `experiments/payment-retry.yaml`, and README explaining the structure and
  verify example repo is complete and well-documented
- [x] 14.8 Document team file ownership patterns: single file per team vs flat
  directory, git blame workflow, file-level RBAC considerations and verify
  documentation helps teams organize their experiments

## 15. Controller Deployment

- [x] 15.1 Generate deployment manifests with `make deploy` and verify manifests
  include Deployment, ServiceAccount, Role, RoleBinding, and CRD
- [x] 15.2 Expose webhook port in Deployment: add Service and Ingress for
  webhook receiver endpoint and verify webhook is accessible from git provider
- [x] 15.3 Test controller deployment to staging cluster and verify controller
  pod starts and reconciles Experiment resources
- [x] 15.4 Verify controller high-availability: test with multiple replicas and
  leader election and verify only one replica is leader at a time

## 16. Integration and Validation

- [x] 16.1 Run full test suite (`make test`) and verify all unit and integration
  tests pass with no flakes (run 3 times)
- [x] 16.2 Run controller locally against test cluster and create sample
  Experiment, verify pods are created, adjust traffic, verify traffic routing
  works, disable experiment, verify cleanup occurs
- [x] 16.3 End-to-end webhook test: create Experiment in cluster, trigger branch
  deletion webhook, verify experiment is auto-disabled and cleanup occurs and
  verify webhook integration end-to-end
- [x] 16.4 Verify no orphaned resources remain after multiple experiment
  create/update/delete cycles including webhook-triggered deletions

## 17. CLI Tool (`exp` Command)

- [x] 17.1 Design CLI tool `exp` command interface: `exp create`, `exp list`,
  `exp get`, `exp set-traffic`, `exp disable` and document command signatures
  and verify CLI design is intuitive
- [x] 17.2 Scaffold CLI project structure: use Cobra for command framework, set
  up kubeconfig loading, cluster context handling, and verify scaffold is ready
  for implementation
- [x] 17.3 Implement `exp create <branch>` command: generate Experiment YAML from
  branch name, optionally write to experiments/ directory, apply to cluster and
  verify command works with sensible defaults
- [x] 17.4 Implement `exp list` command: list running experiments with status,
  traffic mode, and TTL remaining and verify output is clear and useful
- [x] 17.5 Implement `exp set-traffic <name> --mode <none|split|all> --percent
  <0-100>` command: patch experiment traffic settings live and verify traffic
  mode changes apply immediately
- [x] 17.6 Implement `exp disable <name>` command: set enabled: false and trigger
  cleanup and verify resources are removed
- [x] 17.7 Write CLI documentation `docs/cli.md` with examples for each command
  and verify examples are copy-paste ready
- [x] 17.8 Add CLI tests: unit tests for config loading, command argument parsing,
  and integration tests for each command against test cluster and verify test
  coverage exceeds 80%
- [x] 17.9 Implement `exp lint <path>` command: validate Experiment manifests
  client-side against the CRD field constraints (traffic mode, traffic percent,
  workload type, required fields) and the controller's semantic rules (split
  mode requires a host, TTL format, git provider), support multi-document YAML,
  stdin, and a directory mode with a `--recursive` flag, and verify a typo is
  caught locally instead of silently rendering nothing
- [x] 17.10 Implement `exp create --dry-run` as syntactic sugar for `exp lint`:
  assemble the experiment and validate it without contacting the cluster, and
  verify it shares the same validation core as `exp lint`
- [x] 17.11 Add lint and dry-run tests: positive and negative unit tests for the
  shared validation, TTL format parsing, multi-document and directory linting,
  and command-level tests for `exp lint` and `exp create --dry-run`

## 18. CI/CD Workflow - k3d Integration Tests

- [x] 18.1 Create GitHub Actions workflow for unit tests: set up Go, run `make
  test-unit`, upload coverage reports and verify all unit tests pass in CI
- [x] 18.2 Create build job: use podman to build controller image, tag with
  commit SHA, save as artifact for integration tests and verify image builds
  successfully
- [x] 18.3 Create k3d integration test job: install k3d with podman runtime,
  create cluster, deploy controller, run integration tests and verify tests
  pass in CI environment
- [x] 18.4 Create e2e test job: separate k3d cluster for end-to-end scenarios,
  deploy controller, run full workflows and verify e2e tests pass
- [x] 18.5 Create code quality job: run gofmt, go vet, golangci-lint and verify
  code meets quality standards
- [x] 18.6 Create manifest verification job: regenerate manifests with `make
  manifests`, verify no uncommitted changes and validate CRD schema
- [x] 18.7 Create final status check job: aggregate all job results,
  block merges on failure and report comprehensive test results
- [x] 18.8 Document CI workflow in test/README.md: explain GitHub Actions
  setup, how to interpret test results, debugging failed CI runs and what to
  do when tests fail locally vs in CI

## Workflow follow-up

- Archive the change after all tasks are complete and project review
  requirements (if any) are satisfied.
