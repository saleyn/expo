# Dual-Mode Test Implementation Guide

This document describes the remaining test cases for dual-mode experiments and provides patterns for implementation.

## Test File Location

- **Main test file:** `test/e2e/dual_mode_test.go`
- **Test utilities:** `test/utils/dual_mode_helpers.go`

## Completed Tests

### Synced Mode Tests (2 implemented)

✓ **Should render synced-mode experiments as plain Deployments without Experiment CRs**
- Creates a synced-mode experiment YAML
- Verifies no `Experiment` CR is created
- Uses `kubectl apply --dry-run=client` to validate

✓ **Should carry correct ownership labels for GitOps management**
- Renders a synced-mode experiment
- Verifies `app.kubernetes.io/managed-by: gitops` label is present
- Uses JSON output from kubectl for label verification

## Remaining Tests to Implement

### Test 8.5.2: Dynamic-Mode Test

**Location:** `dynamic_mode_test.go` or extend `dual_mode_test.go`

**Pattern:**
```go
It("should create and reconcile dynamic-mode Experiment resources", func() {
    By("creating a dynamic-mode Experiment resource")
    expYAML := utils.ExpDynamicModeYAML("test-dyn", "feature/test-dynamic")
    
    By("applying the resource to the cluster")
    cmd := exec.Command("kubectl", "apply", "-f", "-")
    cmd.Stdin = utils.StringReader(expYAML)
    output, err := utils.Run(cmd)
    Expect(err).NotTo(HaveOccurred())
    
    By("verifying the Experiment CR was created")
    cmd = exec.Command("kubectl", "get", "experiment", "experiment-dyn-test-dyn", "-n", "default")
    Eventually(func() error {
        _, err := utils.Run(cmd)
        return err
    }).Should(Succeed())
    
    By("verifying Expo created the underlying Deployment")
    cmd = exec.Command("kubectl", "get", "deployment", "-l", "experiment-name=test-dyn")
    Eventually(func(g Gomega) {
        output, err := utils.Run(cmd)
        g.Expect(err).NotTo(HaveOccurred())
        g.Expect(output).To(ContainSubstring("experiment-dyn-"))
    }).Should(Succeed())
    
    By("verifying ownership label")
    cmd = exec.Command("kubectl", "get", "experiment", "experiment-dyn-test-dyn", "-o", "json")
    output, err = utils.Run(cmd)
    Expect(output).To(ContainSubstring("expo"))
})
```

**Verification Steps:**
1. Create Experiment CR via kubectl
2. Verify CR exists with `experiment-dyn-` prefix
3. Verify Expo controller reconciled it (Deployment created)
4. Verify `app.kubernetes.io/managed-by: expo` label

**Expected Behavior:**
- Experiment CR is created successfully
- Expo controller watches it and creates underlying Deployment
- Deployment is named with `experiment-dyn-` prefix
- Both resources carry ownership labels

### Test 8.5.3: Naming Convention Test

**Pattern:**
```go
It("should isolate same-branch experiments in both modes", func() {
    By("deploying both synced and dynamic modes for same branch")
    bothModesYAML := utils.ExpBothModesYAML("test-app", "feature/naming-test")
    
    By("applying both modes")
    cmd := exec.Command("kubectl", "apply", "-f", "-")
    cmd.Stdin = utils.StringReader(bothModesYAML)
    output, err := utils.Run(cmd)
    Expect(err).NotTo(HaveOccurred())
    
    By("verifying synced-mode Deployment is named experiment-syn-test-app-syn")
    cmd = exec.Command("kubectl", "get", "deployment", "experiment-syn-test-app-syn")
    Eventually(func() error {
        _, err := utils.Run(cmd)
        return err
    }).Should(Succeed())
    
    By("verifying dynamic-mode Experiment is named experiment-dyn-test-app-dyn")
    cmd = exec.Command("kubectl", "get", "experiment", "experiment-dyn-test-app-dyn")
    Eventually(func() error {
        _, err := utils.Run(cmd)
        return err
    }).Should(Succeed())
    
    By("confirming no naming collision")
    // Both should exist independently
})
```

**Verification Steps:**
1. Deploy both synced and dynamic experiments for same branch
2. Verify synced uses `experiment-syn-` prefix
3. Verify dynamic uses `experiment-dyn-` prefix
4. Confirm both coexist without collision

### Test 8.5.4: Ownership Labels Test

**Pattern:**
```go
It("should enforce ownership labels for each mode", func() {
    By("deploying synced-mode and verifying GitOps label")
    syncedYAML := utils.ExpSyncedModeYAML("test-owner-syn", "feature/test")
    cmd := exec.Command("kubectl", "apply", "-f", "-")
    cmd.Stdin = utils.StringReader(syncedYAML)
    utils.Run(cmd)
    
    cmd = exec.Command("kubectl", "get", "deployment", "-o", "json", "-l", "experiment=true")
    output, err := utils.Run(cmd)
    Expect(output).To(ContainSubstring("gitops"))
    
    By("deploying dynamic-mode and verifying Expo label")
    dynamicYAML := utils.ExpDynamicModeYAML("test-owner-dyn", "feature/test")
    cmd = exec.Command("kubectl", "apply", "-f", "-")
    cmd.Stdin = utils.StringReader(dynamicYAML)
    utils.Run(cmd)
    
    cmd = exec.Command("kubectl", "get", "experiment", "-o", "json")
    output, err = utils.Run(cmd)
    Expect(output).To(ContainSubstring("expo"))
})
```

**Verification Steps:**
1. Deploy synced-mode, verify `app.kubernetes.io/managed-by: gitops`
2. Deploy dynamic-mode, verify `app.kubernetes.io/managed-by: expo`
3. Confirm labels are present and correct per mode

### Test 8.5.5: Traffic Configuration Test

**Pattern:**
```go
It("should respect traffic configuration in synced mode", func() {
    By("deploying synced-mode with traffic: split")
    trafficYAML := `
globals:
  mode: synced
  registry: ghcr.io/test/experiment
experiments:
  - name: test-traffic
    branch: feature/traffic
    mode: synced
    traffic: split
    trafficPercent: 20
    host: api.example.com
    replicas: 1
`
    cmd := exec.Command("kubectl", "apply", "-f", "-")
    cmd.Stdin = utils.StringReader(trafficYAML)
    utils.Run(cmd)
    
    By("verifying Ingress is created with canary weight")
    cmd = exec.Command("kubectl", "get", "ingress", "-o", "json")
    Eventually(func(g Gomega) {
        output, err := utils.Run(cmd)
        g.Expect(err).NotTo(HaveOccurred())
        g.Expect(output).To(ContainSubstring("canary-weight"))
        g.Expect(output).To(ContainSubstring("20"))
    }).Should(Succeed())
    
    By("confirming no Experiment CR interference")
    cmd = exec.Command("kubectl", "get", "experiment", "-o", "json")
    output, err := utils.Run(cmd)
    Expect(output).NotTo(ContainSubstring("experiment-dyn-"))
})
```

**Verification Steps:**
1. Deploy synced-mode with traffic splitting
2. Verify Ingress is created with canary weight (trafficPercent)
3. Confirm no Experiment CR is created
4. Verify traffic configuration is static (requires Git changes to modify)

### Test 8.5.6: Full Suite Run

**Pattern:**
```go
It("should pass all dual-mode tests with 100% success", func() {
    By("running the full k3d test suite")
    // This is a meta-test that documents expected behavior
    // After implementing all above tests, run:
    // make test-e2e
    // All tests should pass (22/22 or similar)
})
```

**Verification Steps:**
1. Run `make test-e2e` or `make test-k3d`
2. All dual-mode tests should pass
3. Existing tests should continue passing (no regressions)

## Helper Functions Available

From `test/utils/dual_mode_helpers.go`:

```go
// Generate synced-mode experiment YAML
utils.ExpSyncedModeYAML(name, branch) string

// Generate dynamic-mode experiment YAML
utils.ExpDynamicModeYAML(name, branch) string

// Generate dynamic-mode with traffic splitting
utils.ExpDynamicModeWithTrafficYAML(name, branch, trafficPercent) string

// Generate both modes for same branch
utils.ExpBothModesYAML(name, branch) string

// Pipe string to kubectl
utils.StringReader(s) io.Reader

// Execute kubectl command
utils.Run(cmd) (string, error)
```

## Key Patterns

**Setup:** Use helper functions to generate YAML
```go
expYAML := utils.ExpDynamicModeYAML("test-name", "feature/branch")
```

**Apply:** Pipe YAML to kubectl
```go
cmd := exec.Command("kubectl", "apply", "-f", "-")
cmd.Stdin = utils.StringReader(expYAML)
output, err := utils.Run(cmd)
```

**Verify:** Use `Eventually` for async operations
```go
Eventually(func(g Gomega) {
    cmd := exec.Command("kubectl", "get", "deployment", "experiment-syn-test")
    output, err := utils.Run(cmd)
    g.Expect(err).NotTo(HaveOccurred())
}).Should(Succeed())
```

**Cleanup:** Delete resources after test
```go
cmd := exec.Command("kubectl", "delete", "experiment", "experiment-dyn-test", "-n", "default")
utils.Run(cmd)
```

## Expected Outcomes

After implementing all remaining tests:

1. **Naming conventions verified:** `experiment-syn-` and `experiment-dyn-` prefixes prevent collisions
2. **Mode isolation confirmed:** Synced mode produces plain K8s resources; dynamic mode produces Experiment CRs
3. **Ownership clarity:** GitOps tool manages synced; Expo manages dynamic
4. **Traffic configuration:** Static in synced (Git owns); dynamic in dynamic (Expo owns)
5. **100% k3d test pass rate:** All dual-mode behaviors verified on real cluster

## Next Steps

1. Implement tests 8.5.2 through 8.5.5 using the patterns above
2. Run `make test-e2e` to verify all tests pass
3. Continue with CI pipeline integration (Section 9)
4. Add documentation examples (Section 10)
