# Tasks

## 1. Admission Webhook Validation

- [x] 1.1 Implement naming convention validation in webhook: reject experiments not matching `experiment-dyn-*`. Verify: `kubectl apply -f invalid-name.yaml` returns error "must follow convention: experiment-dyn-*"
- [x] 1.2 Implement traffic mode validation in webhook: reject traffic values outside `none`, `split`, `all`. Verify: `kubectl apply -f invalid-traffic.yaml` returns error "traffic must be 'none', 'split', or 'all'"
- [x] 1.3 Implement host requirement validation: reject `traffic: split` or `traffic: all` without `host` field. Verify: `kubectl apply -f split-no-host.yaml` returns error "host field is required"
- [x] 1.4 Implement workload type validation: reject workloadType values outside `Deployment`, `StatefulSet`. Verify: `kubectl apply -f invalid-workload.yaml` returns error "workloadType must be 'Deployment' or 'StatefulSet'"
- [x] 1.5 Integrate cluster list into webhook configuration and implement cluster name validation: reject targetClusters that don't match known list. Verify: `kubectl apply -f invalid-cluster.yaml` returns error listing valid cluster names
- [x] 1.6 Add unit tests for each webhook validation rule. Verify: `go test ./pkg/webhook/...` passes with 100% coverage of validation logic

## 2. Controller-Side Validation

- [x] 2.1 Implement baseline pod selection validation in reconciliation: fail if `baselineSelector` matches 0 pods. Verify: Create experiment with invalid selector, check that reconciliation fails and SpecValid condition is false
- [x] 2.2 Implement cluster targeting re-validation during reconciliation: fail if targetClusters contains unknown cluster. Verify: Create experiment with invalid cluster, check SpecValid=false with appropriate message
- [x] 2.3 Add unit tests for controller-side validation logic. Verify: `go test ./internal/controller/...` passes for all validation scenarios

## 3. Status Conditions: ControllerActive

- [x] 3.1 Add ControllerActive condition to Experiment status struct. Verify: `kubectl describe experiment` shows ControllerActive condition
- [x] 3.2 Implement logic to set ControllerActive=true during every reconciliation. Verify: Create experiment, check ControllerActive is true within 60 seconds
- [ ] 3.3 Implement logic to track ControllerActive staleness: timestamp updates on every reconciliation. Verify: Stop controller, check that ControllerActive condition doesn't update for >60 seconds
- [ ] 3.4 Add integration test: verify ControllerActive reflects controller presence. Verify: `go test ./test/integration/... -run ControllerActive` passes

## 4. Status Conditions: SpecValid

- [x] 4.1 Add SpecValid condition to Experiment status struct. Verify: `kubectl describe experiment` shows SpecValid condition
- [x] 4.2 Set SpecValid=true when all validation checks pass. Verify: Create valid experiment, check SpecValid=true
- [x] 4.3 Set SpecValid=false with specific messages for each validation failure (naming, cluster, baseline, traffic mode). Verify: Create invalid experiments, check SpecValid=false with appropriate messages for each error type
- [x] 4.4 Add unit tests for SpecValid condition updates. Verify: `go test ./internal/controller/... -run SpecValid` passes

## 5. Status Conditions: ResourcesCreated

- [x] 5.1 Add ResourcesCreated condition to Experiment status struct. Verify: `kubectl describe experiment` shows ResourcesCreated condition
- [x] 5.2 Set ResourcesCreated=false with message "Waiting for Deployment creation" when workload creation is pending. Verify: Create experiment, check ResourcesCreated is false initially, then true after Deployment appears
- [x] 5.3 Set ResourcesCreated=false with specific error messages when creation fails (quota exceeded, image pull error, etc.). Verify: Create experiment that hits quota limit, check ResourcesCreated=false with quota error message
- [ ] 5.4 Add integration test for ResourcesCreated condition lifecycle. Verify: `go test ./test/integration/... -run ResourcesCreated` passes

## 6. Status Conditions: TrafficRouted

- [ ] 6.1 Add TrafficRouted condition to Experiment status struct. Verify: `kubectl describe experiment` shows TrafficRouted condition
- [ ] 6.2 For `traffic: none` experiments, always set TrafficRouted=true (no routing needed). Verify: Create `traffic: none` experiment, check TrafficRouted=true immediately
- [ ] 6.3 For `traffic: split` and `traffic: all`, track Service and Ingress creation: TrafficRouted=false while pending, true when created. Verify: Create split-mode experiment, check TrafficRouted progresses from false→true
- [ ] 6.4 Implement canary conflict detection: set TrafficRouted=false with conflict message if another split experiment exists on same host. Verify: Create two split experiments on same host, second one has TrafficRouted=false with conflict message
- [ ] 6.5 Add integration test for TrafficRouted condition in all traffic modes. Verify: `go test ./test/integration/... -run TrafficRouted` passes

## 7. Status Conditions: Ready

- [ ] 7.1 Add Ready condition as aggregate of all prerequisites. Verify: `kubectl describe experiment` shows Ready condition
- [ ] 7.2 Set Ready=true only when: SpecValid=true AND ResourcesCreated=true AND TrafficRouted=true AND pod replicas running. Verify: Create valid experiment, check Ready progresses to true as prerequisites are met
- [ ] 7.3 Set Ready=false when any prerequisite fails (spec invalid, creation fails, traffic conflict, etc.). Verify: Create valid experiment, then patch to invalid state, check Ready→false immediately
- [ ] 7.4 Add integration test for Ready condition state machine. Verify: `go test ./test/integration/... -run Ready` passes

## 8. CLI Tool Enhancement (exp lint)

- [ ] 8.1 Enhance `exp lint` to validate naming convention against `experiment-dyn-*` for Experiment CRs. Verify: `exp lint invalid-name.yaml` reports naming error
- [ ] 8.2 Add traffic mode validation to `exp lint`. Verify: `exp lint invalid-traffic.yaml` reports traffic mode error
- [ ] 8.3 Add host requirement validation to `exp lint` for split/all modes. Verify: `exp lint split-no-host.yaml` reports missing host error
- [ ] 8.4 Add cluster name validation to `exp lint` (use cluster list from config file or flag). Verify: `exp lint invalid-cluster.yaml` reports invalid cluster name with list of valid clusters
- [ ] 8.5 Add baseline selector validation to `exp lint`: warns if selector appears suspicious (e.g., label doesn't match Kubernetes conventions). Verify: `exp lint suspicious-selector.yaml` reports warning
- [ ] 8.6 Add unit tests for all `exp lint` validation rules. Verify: `go test ./cmd/exp/... -run Lint` passes

## 9. Documentation and Examples

- [ ] 9.1 Document status conditions in API reference (docs/api.md): what each condition means, possible values, and what to watch for. Verify: docs/api.md has section on status conditions with examples
- [ ] 9.2 Create troubleshooting guide entries for common SpecValid failures (naming, cluster, baseline). Verify: docs/troubleshooting.md has 3+ entries with example errors and fixes
- [ ] 9.3 Add example YAML files showing valid and invalid experiments for lint testing. Verify: examples/experiments/ contains valid, invalid-name, invalid-traffic, invalid-cluster examples
- [ ] 9.4 Update deployment guide to document cluster list configuration for admission webhook. Verify: docs/deployment.md explains how to configure known clusters for webhook validation

## 10. Integration and E2E Testing

- [ ] 10.1 Write comprehensive k3d e2e test: create valid experiment, verify all conditions progress correctly to Ready=true. Verify: `go test ./test/e2e/... -run Validation/Valid` passes
- [ ] 10.2 Write e2e test: create experiment with invalid naming, verify rejection at admission time. Verify: `go test ./test/e2e/... -run Validation/NamingConvention` passes
- [ ] 10.3 Write e2e test: create experiment with invalid cluster, verify SpecValid=false. Verify: `go test ./test/e2e/... -run Validation/Cluster` passes
- [ ] 10.4 Write e2e test: attempt to create two split-mode experiments on same host, verify second is rejected with traffic conflict message. Verify: `go test ./test/e2e/... -run Validation/CanaryConflict` passes
- [ ] 10.5 Write e2e test: create experiment without baseline pods, verify SpecValid=false. Verify: `go test ./test/e2e/... -run Validation/Baseline` passes
- [ ] 10.6 Run full test suite and verify all tests pass. Verify: `make test` returns 0 exit code with all tests passing

## Workflow follow-up

- Archive the change after the project's standard review process is satisfied and all tests pass.
- Merge to main branch and release in next version.
- Monitor production for any issues with new validation rules or status conditions.

