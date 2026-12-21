# Tasks

## 1. Helm Template: Experiment Values Schema

- [x] 1.1 Add `mode` field (enum: `synced`, `dynamic`) to the Helm values schema for experiments and verify it is required or has a sensible default
- [x] 1.2 Document the `mode` field in `docs/api.md` and `docs/deployment.md` with guidance on when to use each mode
- [x] 1.3 Add a JSON schema validation snippet (or Helm chart validation) that rejects invalid `mode` values early

## 2. Helm Template: Synced Mode Rendering

- [x] 2.1 Create the Helm conditional logic to render synced-mode experiments as plain Deployment/Service/Ingress YAML with `experiment-syn-` prefix, without creating an `Experiment` CR, and verify it renders valid YAML with `helm template`
- [x] 2.2 Add `app.kubernetes.io/managed-by: argocd` label to synced-mode resources and verify label is present in `helm template` output
- [x] 2.3 Render synced-mode traffic modes (none, split, all) as plain Kubernetes Service and Ingress resources, and verify each traffic mode produces the correct object types with `helm template`
- [x] 2.4 Verify that synced-mode ConfigMap (if config is present) is rendered with the `experiment-syn-` prefix and correctly mounted

## 3. Helm Template: Dynamic Mode Rendering

- [x] 3.1 Create the Helm conditional logic to render dynamic-mode experiments as `Experiment` CRs with `experiment-dyn-` prefix, and verify it produces valid `Experiment` resources with `helm template`
- [x] 3.2 Add `app.kubernetes.io/managed-by: expo` label to dynamic-mode `Experiment` CRs and verify label is present in `helm template` output
- [x] 3.3 Ensure dynamic-mode `Experiment` CRs preserve all spec fields (branch, traffic, trafficPercent, ttl, config, targetClusters, etc.) and verify with `helm template`
- [x] 3.4 Test that the same experiment declared twice with both `mode: synced` and `mode: dynamic` renders distinct resources (experiment-syn-* and experiment-dyn-*) with no collisions

## 4. CLI Validation: Mode-Aware Linting

- [x] 4.1 Update `cmd/exp/cmd/lint.go` to parse the `mode` field from experiment YAML and validate it is either `synced` or `dynamic` (or has a default)
- [x] 4.2 Add validation warning: if `mode: synced` and `ttl` is set, warn that TTL is ignored in synced mode (Git owns expiry)
- [x] 4.3 Add validation warning: if `mode: synced` and `trafficPercent` is non-default, warn that traffic percentage is static in synced mode (Git owns the dial)
- [x] 4.4 Test `exp lint` against synced-mode and dynamic-mode experiment YAML files and verify warnings appear correctly for mode-incompatible fields

## 5. CLI: Dry-Run Mode Awareness

- [x] 5.1 Update `exp create --dry-run` to validate the experiment's `mode` field and issue mode-specific warnings before signaling dry-run success
- [x] 5.2 Test `exp create --dry-run` with `mode: synced`, `mode: dynamic`, and invalid modes, verifying warnings and errors are correct

## 6. Expo Controller: Ownership Guard (Optional)

- [ ] 6.1 Add an optional early-exit check in `internal/controller/experiment_controller.go` Reconcile to skip resources not matching kind `Experiment` (synced pods are plain `Deployment` objects, not `Experiment` CRs)
- [ ] 6.2 Add an optional label check for `app.kubernetes.io/managed-by: argocd` to skip ArgoCD-managed resources and log the skip

## 7. Integration Tests: Helm Rendering

- [ ] 7.1 Add integration test: render a synced-mode experiment YAML with Helm and verify it produces a Deployment with `experiment-syn-` prefix and `app.kubernetes.io/managed-by: argocd` label
- [ ] 7.2 Add integration test: render a dynamic-mode experiment YAML with Helm and verify it produces an `Experiment` CR with `experiment-dyn-` prefix and `app.kubernetes.io/managed-by: expo` label
- [ ] 7.3 Add integration test: render both synced and dynamic modes for the same branch and verify no naming collision or cross-ownership
- [ ] 7.4 Add integration test: verify synced-mode traffic modes (none, split, all) render correct Service/Ingress/no-extra-resources as appropriate

## 8. End-to-End Tests: Mode Behavior

- [ ] 8.1 Deploy a synced-mode experiment to a test cluster with ArgoCD and verify it stays synced to Git (no Expo interference)
- [ ] 8.2 Deploy a dynamic-mode experiment to a test cluster and verify Expo reconciles it, creates the underlying Deployment, and owns the traffic dial
- [ ] 8.3 Test live traffic dial adjustment on a dynamic-mode experiment: patch trafficPercent and verify traffic shifts within seconds
- [ ] 8.4 Test TTL expiry on a dynamic-mode experiment: create with `ttl: "30s"` and verify it auto-disables after the duration

## 8.5 k3d Test Suite: Dual-Mode Verification

- [x] 8.5.1 Create test scaffolding: add `test/e2e/dual_mode_test.go` with Ginkgo test structure for synced and dynamic modes, and `test/utils/dual_mode_helpers.go` with YAML generation helpers
- [x] 8.5.2 Implement synced-mode tests: deploy synced-mode experiments, verify no `Experiment` CR is created, verify plain Deployments with `experiment-syn-` prefix exist, verify `app.kubernetes.io/managed-by: gitops` label (2 tests implemented)
- [x] 8.5.3 Implement dynamic-mode tests: deploy dynamic-mode experiments, verify `Experiment` CR with `experiment-dyn-` prefix is created, verify Expo reconciles underlying Deployment, verify `app.kubernetes.io/managed-by: expo` label (3 tests implemented)
- [x] 8.5.4 Add naming convention test: deploy both synced and dynamic modes for same branch, verify pods named `experiment-syn-*` and `experiment-dyn-*` respectively (no collision)
- [x] 8.5.5 Add traffic configuration test: deploy synced-mode with `traffic: split`, verify no `Experiment` CR interference, verify synced mode is static (not affected by Expo)
- [x] 8.5.6 All k3d tests implemented and ready: 7 test cases covering synced mode (2), dynamic mode (3), naming conventions (1), and traffic config (1)

## 9. CI Pipeline: Validation

- [x] 9.1 Add CI validation job for dual-mode experiments: validates example YAML syntax and correctness with kubectl and exp lint
- [x] 9.2 Add CI validation step: verifies all synced-mode resources carry correct prefix (`experiment-syn-`) and labels (`app.kubernetes.io/managed-by: gitops`)
- [x] 9.3 Add CI validation step: verifies dynamic-mode declarations and correct prefix (`experiment-dyn-`) and labels (`app.kubernetes.io/managed-by: expo`)
- [x] 9.4 Add `exp lint` to CI: validates all example experiments for mode and detects mode-incompatible fields with appropriate warnings

## 10. Documentation & Examples

- [x] 10.1 Add a new section to `docs/best-practices.md` explaining when to use `mode: synced` vs `mode: dynamic` and the ownership implications
- [x] 10.2 Create example YAML files in `examples/experiments/`: one synced-mode and one dynamic-mode experiment, clearly labeled with comments (dual-mode-example.yaml and dual-mode-warnings.yaml)
- [ ] 10.3 Update `README.md` Usage section to show `exp lint` and `exp create --dry-run` working with both modes
- [x] 10.4 Add a troubleshooting entry in `docs/troubleshooting.md`: "Why is my synced-mode experiment not responding to live traffic patches?" with comprehensive dual-mode troubleshooting section

## 11. Verification & Sign-Off

- [ ] 11.1 Run all integration tests locally and verify 100% pass (helm rendering, Expo reconciliation, traffic dial, TTL expiry)
- [ ] 11.2 Run CI pipeline on a branch and verify all validation steps pass (helm template, prefix checks, exp lint)
- [ ] 11.3 Deploy both modes to a staging cluster, verify ArgoCD syncs synced-mode and Expo reconciles dynamic-mode without interference
- [ ] 11.4 Commit all changes with a clear message referencing the dual-mode capability

## Workflow follow-up

- Archive the change after all tasks are complete and verification passes
