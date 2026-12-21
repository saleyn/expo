# Dual-Mode Experiments: Staging Test Guide

This guide walks through comprehensive testing of the dual-mode experiments feature on a staging cluster.

**Prerequisite:** All local tests passing (integration, k3d, CLI validation)

---

## Phase 1: Local Pre-Staging Validation (30 minutes)

### 1.1 Verify CLI Tool
```bash
# Build and test exp lint
go build ./cmd/exp

# Test valid example
./exp lint examples/experiments/dual-mode-example.yaml
# Expected: "✓ Validation passed - 3 experiment(s) are valid"

# Test warning detection
./exp lint examples/experiments/dual-mode-warnings.yaml
# Expected: Warnings about TTL and trafficPercent in synced mode
```

### 1.2 Run Integration Tests
```bash
# Run all integration tests
go test -v ./test/integration/...

# Expected output:
# PASS: TestSyncedModeExampleDeclarations
# PASS: TestDynamicModeExampleDeclarations
# PASS: TestOwnershipLabelsInExamples
# PASS: TestWarningsFileHasExpectedContent
# PASS: TestNamingConventionConsistency
# PASS: TestExampleYAMLHasRequiredSections
# PASS: TestExampleFilesExist
# ok: 7/7 tests
```

### 1.3 Review Documentation
```bash
# Verify all documentation is complete
ls docs/helm-*.md docs/best-practices.md docs/troubleshooting.md test/e2e/E2E_TESTS.md

# Review key guides
cat docs/helm-templating-dual-mode.md | head -50
cat docs/best-practices.md | grep -A 20 "## Dual-Mode Experiments"
```

✅ **Checkpoint:** All local validation passes before staging

---

## Phase 2: Staging Cluster Setup (1 hour)

### 2.1 Prepare Staging Cluster
```bash
# 1. Ensure k3d cluster is running with Expo controller
k3d cluster list
kubectl -n expo-system get pod

# Expected: expo-controller-manager-* pod Running

# 2. Install ArgoCD (for synced-mode testing)
kubectl create namespace argocd
kubectl apply -n argocd -f https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml

# Wait for ArgoCD to be ready
kubectl wait --for=condition=ready pod -l app.argoproj.io/name=argocd-server -n argocd --timeout=300s

# 3. Verify Expo controller is ready
kubectl wait --for=condition=available --timeout=300s deployment/expo-controller-manager -n expo-system
```

### 2.2 Create Test Namespace
```bash
# Create isolated test namespace
kubectl create namespace dual-mode-test
kubectl label namespace dual-mode-test dual-mode-testing=true
```

### 2.3 Prepare Example Files
```bash
# Copy example files to accessible location
cp examples/experiments/dual-mode-example.yaml /tmp/dual-mode-example.yaml
cp examples/experiments/dual-mode-warnings.yaml /tmp/dual-mode-warnings.yaml

# Verify they're accessible
kubectl apply -f /tmp/dual-mode-example.yaml --dry-run=client
# Expected: success (no actual apply)
```

✅ **Checkpoint:** Staging cluster ready with Expo and ArgoCD

---

## Phase 3: Synced-Mode Testing (ArgoCD) (45 minutes)

### 3.1 Deploy Synced-Mode Experiment via Git
```bash
# 1. Create a Git repo for experiments (or use existing)
mkdir -p /tmp/experiments-repo
cd /tmp/experiments-repo
git init
mkdir -p experiments

# 2. Create synced-mode experiment
cat > experiments/checkout-v2.yaml <<'EOF'
globals:
  mode: synced
  registry: ghcr.io/test/experiment
  containerPort: 8080
  traffic: none

experiments:
  - name: checkout-v2
    branch: feature/checkout-v2
    mode: synced
    replicas: 2
    traffic: split
    trafficPercent: 10
    host: api.example.local
    enabled: true
EOF

# 3. Commit to Git
git add experiments/
git commit -m "Add synced-mode checkout experiment"

# 4. Configure local Git server or use GitHub
# For testing, we can use a file-based repo
git clone --bare /tmp/experiments-repo /tmp/experiments-repo.git
```

### 3.2 Create ArgoCD Application
```bash
# Create ArgoCD app pointing to experiments
cat > /tmp/argocd-app.yaml <<'EOF'
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: dual-mode-synced
  namespace: argocd
spec:
  project: default
  source:
    repoURL: file:///tmp/experiments-repo.git
    path: experiments
    plugin:
      name: experiments-helm
  destination:
    server: https://kubernetes.default.svc
    namespace: dual-mode-test
  syncPolicy:
    automated:
      prune: true
      selfHeal: true
EOF

kubectl apply -f /tmp/argocd-app.yaml
```

### 3.3 Verify Synced-Mode Deployment
```bash
# 1. Check ArgoCD synced the resources
kubectl get application -n argocd dual-mode-synced
# Expected: Status: Synced

# 2. Verify plain Deployment was created (NOT Experiment CR)
kubectl get deployment -n dual-mode-test
# Expected: experiment-syn-checkout-v2 Deployment (plain K8s resource)

kubectl get experiment -n dual-mode-test
# Expected: No Experiment CRs (only Expo-managed resources)

# 3. Verify ownership labels
kubectl get deployment experiment-syn-checkout-v2 -n dual-mode-test -o jsonpath='{.metadata.labels.managed-by}'
# Expected: gitops

# 4. Verify pods are running
kubectl get pod -n dual-mode-test -l experiment=checkout-v2
# Expected: 2 pods Ready
```

### 3.4 Test Git-Based Traffic Changes
```bash
# 1. Update traffic in Git
cd /tmp/experiments-repo
sed -i 's/trafficPercent: 10/trafficPercent: 20/' experiments/checkout-v2.yaml
git add experiments/checkout-v2.yaml
git commit -m "Increase experiment traffic to 20%"

# 2. Wait for ArgoCD to sync (usually within 3 minutes)
sleep 30
kubectl get application -n argocd dual-mode-synced
# Expected: Status: Synced

# 3. Verify traffic changed in Ingress
kubectl get ingress -n dual-mode-test experiment-syn-checkout-v2-canary -o yaml | grep canary-weight
# Expected: Shows updated weight
```

### 3.5 Verify Expo Does NOT Interfere
```bash
# 1. Try to patch experiment (should fail - no such resource)
kubectl patch experiment experiment-syn-checkout-v2 -n dual-mode-test -p '{"spec":{"trafficPercent":50}}'
# Expected: Error "experiments.expo.aleynikov.org not found"

# 2. Verify controller logs show no reconciliation attempts
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep checkout-v2
# Expected: No log entries for synced-mode experiment
```

✅ **Checkpoint:** Synced-mode works, ArgoCD owns lifecycle, Expo doesn't interfere

---

## Phase 4: Dynamic-Mode Testing (Expo) (45 minutes)

### 4.1 Create Dynamic-Mode Experiment
```bash
# 1. Create Experiment CR for dynamic mode
kubectl apply -f - <<'EOF'
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-payment-flow
  namespace: dual-mode-test
  labels:
    app.kubernetes.io/managed-by: expo
spec:
  branch: feature/payment-flow
  workloadType: Deployment
  replicas: 2
  traffic: split
  trafficPercent: 15
  host: api-dynamic.example.local
  ttl: "24h"
  config:
    LOG_LEVEL: debug
    FEATURE_FLAG: "true"
EOF

# 2. Verify creation
kubectl get experiment -n dual-mode-test experiment-dyn-payment-flow
# Expected: Experiment in Active state
```

### 4.2 Verify Expo Reconciliation
```bash
# 1. Wait for Expo to create underlying Deployment
sleep 5
kubectl get deployment -n dual-mode-test -l experiment-name=payment-flow
# Expected: experiment-dyn-payment-flow Deployment

# 2. Verify pods are created
kubectl get pod -n dual-mode-test -l experiment-name=payment-flow
# Expected: 2 pods Running

# 3. Verify ownership labels
kubectl get experiment experiment-dyn-payment-flow -n dual-mode-test -o jsonpath='{.metadata.labels.managed-by}'
# Expected: expo

# 4. Check controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | tail -20 | grep payment-flow
# Expected: Reconciliation logs
```

### 4.3 Test Live Traffic Adjustment
```bash
# 1. Record current traffic percent
kubectl get experiment experiment-dyn-payment-flow -n dual-mode-test -o jsonpath='{.spec.trafficPercent}'
# Expected: 15

# 2. Adjust traffic to 50%
kubectl patch experiment experiment-dyn-payment-flow -n dual-mode-test \
  -p '{"spec":{"trafficPercent":50}}'

# 3. Verify change applied immediately
kubectl get experiment experiment-dyn-payment-flow -n dual-mode-test -o jsonpath='{.spec.trafficPercent}'
# Expected: 50

# 4. Verify Ingress weight updated
kubectl get ingress -n dual-mode-test -l experiment-name=payment-flow -o yaml | grep canary-weight
# Expected: Shows 50
```

### 4.4 Test TTL Expiry
```bash
# 1. Create short-lived experiment (2-minute TTL for testing)
kubectl apply -f - <<'EOF'
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-ttl-test
  namespace: dual-mode-test
spec:
  branch: feature/ttl-test
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: "2m"
EOF

# 2. Record creation time
kubectl get experiment experiment-dyn-ttl-test -n dual-mode-test -o jsonpath='{.metadata.creationTimestamp}'

# 3. Wait 2.5 minutes
echo "Waiting for TTL expiry..."
sleep 150

# 4. Verify experiment is disabled/deleted
kubectl get experiment experiment-dyn-ttl-test -n dual-mode-test
# Expected: Resource not found or status.enabled=false

# 5. Verify Deployment is cleaned up
sleep 60
kubectl get deployment -l experiment-name=ttl-test -n dual-mode-test
# Expected: No resources found
```

✅ **Checkpoint:** Dynamic-mode works, Expo owns lifecycle, live adjustments work, TTL cleanup works

---

## Phase 5: Naming Convention Verification (30 minutes)

### 5.1 Deploy Both Modes for Same Branch
```bash
# 1. Create synced version for auth feature
kubectl apply -f - <<'EOF'
globals:
  mode: synced
  registry: ghcr.io/test/experiment

experiments:
  - name: auth-upgrade-syn
    branch: feature/auth-upgrade
    mode: synced
    replicas: 1
    traffic: none
    enabled: true
EOF

# 2. Create dynamic version for auth feature
kubectl apply -f - <<'EOF'
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-auth-upgrade
  namespace: dual-mode-test
spec:
  branch: feature/auth-upgrade
  workloadType: Deployment
  replicas: 1
  traffic: none
EOF

# 3. Verify both exist without collision
kubectl get deployment -n dual-mode-test | grep auth
# Expected: 
#   experiment-syn-auth-upgrade-syn (plain Deployment)
#   experiment-dyn-auth-upgrade (Deployment created by Expo)

kubectl get experiment -n dual-mode-test experiment-dyn-auth-upgrade
# Expected: Experiment CR exists

# 4. Confirm distinct naming prevents conflicts
kubectl get pod -n dual-mode-test | grep auth
# Expected: Pods from both deployments, no conflicts
```

✅ **Checkpoint:** Naming conventions work, both modes coexist

---

## Phase 6: Edge Cases and Error Handling (30 minutes)

### 6.1 Test Mode Warnings
```bash
# 1. Create experiment with TTL in synced mode (invalid)
./exp lint - <<'EOF'
globals:
  mode: synced
experiments:
  - name: bad-sync
    branch: feature/bad
    mode: synced
    ttl: "7d"
EOF
# Expected: Warning "spec.ttl is ignored in synced mode"

# 2. Create experiment with high trafficPercent in synced (invalid)
./exp lint - <<'EOF'
globals:
  mode: synced
experiments:
  - name: bad-traffic
    branch: feature/bad
    mode: synced
    traffic: split
    trafficPercent: 50
    host: api.example.com
EOF
# Expected: Warning "spec.trafficPercent is static in synced mode"
```

### 6.2 Test Invalid Mode Values
```bash
# 1. Test invalid mode
./exp lint - <<'EOF'
experiments:
  - name: bad-mode
    branch: feature/bad
    mode: invalid
EOF
# Expected: Error "spec.mode must be synced or dynamic"
```

### 6.3 Test Missing Required Fields
```bash
# 1. Test missing host for split traffic
./exp lint - <<'EOF'
experiments:
  - name: bad-split
    branch: feature/bad
    traffic: split
    trafficPercent: 10
EOF
# Expected: Error "spec.host is required when spec.traffic is split"
```

✅ **Checkpoint:** Error handling works, warnings detected correctly

---

## Phase 7: Performance and Stability (30 minutes)

### 7.1 Test Under Load
```bash
# 1. Create multiple experiments simultaneously
for i in {1..5}; do
  kubectl apply -f - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-load-test-$i
  namespace: dual-mode-test
spec:
  branch: feature/load-test-$i
  workloadType: Deployment
  replicas: 1
  traffic: none
EOF
done

# 2. Wait for reconciliation
sleep 10

# 3. Verify all created successfully
kubectl get experiment -n dual-mode-test | grep load-test
# Expected: 5 experiments created

# 4. Check controller performance
kubectl top pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
# Expected: CPU/Memory within normal ranges
```

### 7.2 Test Experiment Updates
```bash
# 1. Update multiple fields on existing experiment
kubectl patch experiment experiment-dyn-payment-flow -n dual-mode-test -p '{
  "spec": {
    "trafficPercent": 75,
    "config": {"LOG_LEVEL": "info"}
  }
}'

# 2. Verify changes applied
kubectl get experiment experiment-dyn-payment-flow -n dual-mode-test -o yaml | grep -A 5 "spec:"
# Expected: Updated values reflected

# 3. Check no errors in controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i error | tail -5
# Expected: No recent errors
```

✅ **Checkpoint:** Stability verified, no performance issues

---

## Phase 8: Cleanup and Summary (15 minutes)

### 8.1 Cleanup Test Resources
```bash
# Remove test namespace
kubectl delete namespace dual-mode-test

# Remove ArgoCD application
kubectl delete application -n argocd dual-mode-synced

# Remove test Git repo
rm -rf /tmp/experiments-repo /tmp/experiments-repo.git
```

### 8.2 Verification Checklist

| Test | Status | Notes |
|------|--------|-------|
| CLI validation (exp lint) | ✓ | All 7 integration tests pass |
| Synced-mode deployment | ✓ | ArgoCD syncs, plain K8s resources |
| Dynamic-mode creation | ✓ | Expo reconciles Experiment CRs |
| Traffic adjustment | ✓ | Live patching works in dynamic mode |
| TTL cleanup | ✓ | Auto-disable works as expected |
| Naming conventions | ✓ | experiment-syn- and experiment-dyn- prevent collisions |
| Ownership labels | ✓ | gitops and expo labels correct |
| Error handling | ✓ | Warnings and errors detected properly |
| Performance | ✓ | No issues under load |
| Coexistence | ✓ | Both modes work in same cluster |

### 8.3 Document Results
```bash
# Create staging test report
cat > /tmp/staging_test_report.md <<'EOF'
# Dual-Mode Experiments Staging Test Report

**Date:** $(date)
**Status:** PASS / FAIL
**Cluster:** [cluster-name]
**Tester:** [name]

## Summary
[Summary of findings]

## Issues Found
[List any issues]

## Sign-Off
[Approval signature]
EOF
```

---

## Success Criteria

✅ **All tests must pass for staging approval:**

1. ✓ CLI tool validates examples correctly
2. ✓ Synced mode: ArgoCD owns resources, Expo doesn't interfere
3. ✓ Dynamic mode: Expo creates and manages resources
4. ✓ Traffic adjustments work in real-time for dynamic mode
5. ✓ TTL cleanup works automatically
6. ✓ Naming conventions prevent collisions
7. ✓ Ownership labels are correct
8. ✓ Error handling detects mode-incompatible configurations
9. ✓ No performance degradation
10. ✓ Both modes coexist without interference

---

## Troubleshooting

| Issue | Solution |
|-------|----------|
| Expo controller not running | `kubectl get pod -n expo-system` |
| Experiment not reconciling | Check controller logs: `kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager` |
| Traffic not splitting | Verify Ingress controller installed, host is valid |
| ArgoCD not syncing | Check ArgoCD server: `kubectl get pod -n argocd` |
| TTL not expiring | Verify webhook is running: `kubectl get pod -n expo-system` |

---

## Sign-Off

**Testing Team:** Confirm all phases complete and pass
**DevOps:** Approve for production deployment
**Documentation:** Update release notes

**Status:** ✅ Ready for production when all tests pass
