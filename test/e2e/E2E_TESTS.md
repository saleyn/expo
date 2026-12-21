# End-to-End Tests: Dual-Mode Behavior

This document describes the E2E tests for dual-mode experiments that validate mode behavior on a real Kubernetes cluster with ArgoCD/Flux.

## Overview

E2E tests verify that:
1. **Synced mode** resources are managed by GitOps tools, not Expo
2. **Dynamic mode** resources are managed by Expo, not GitOps tools
3. **Traffic control** works as expected for each mode
4. **TTL cleanup** works in dynamic mode
5. **Naming conventions** prevent collisions

## Test Environment Setup

**Prerequisites:**
- Running k3d cluster with Expo controller deployed
- ArgoCD or Flux installed (for synced-mode tests)
- Example experiment YAML files ready

**Namespace:** Use `default` or `e2e-test` for isolation

---

## Test 8.1: Synced-Mode ArgoCD Integration

**Goal:** Verify synced-mode experiments stay under Git/ArgoCD control

**Setup:**
```bash
# 1. Create a Git repository with experiment config
git init example-repo
cd example-repo
mkdir -p experiments
cat > experiments/checkout-v2.yaml <<EOF
globals:
  mode: synced
  registry: ghcr.io/test/app

experiments:
  - name: checkout-v2
    branch: feature/checkout-v2
    mode: synced
    traffic: split
    trafficPercent: 10
    host: api.example.local
EOF
git add .
git commit -m "Add checkout-v2 experiment"
git push origin main

# 2. Create ArgoCD Application pointing to this repo
kubectl apply -f - <<EOF
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: experiments
  namespace: argocd
spec:
  project: default
  source:
    repoURL: <your-repo-url>
    path: experiments
  destination:
    server: https://kubernetes.default.svc
    namespace: default
EOF
```

**Test Steps:**

1. **Verify ArgoCD synced the resources**
   ```bash
   kubectl get deployment -l experiment=checkout-v2
   # Should see: experiment-syn-checkout-v2 Deployment
   ```

2. **Verify no Experiment CR was created**
   ```bash
   kubectl get experiment -n default
   # Should NOT contain experiment-dyn-checkout-v2
   ```

3. **Verify ownership labels**
   ```bash
   kubectl get deployment experiment-syn-checkout-v2 -o jsonpath='{.metadata.labels.managed-by}'
   # Should output: gitops
   ```

4. **Attempt to change traffic via kubectl patch (should NOT work)**
   ```bash
   kubectl patch experiment experiment-syn-checkout-v2 \
     -p '{"spec":{"trafficPercent":50}}'
   # Should fail (no such resource) or be ignored
   ```

5. **Change traffic via Git commit (SHOULD work)**
   ```bash
   # Edit experiments/checkout-v2.yaml: change trafficPercent: 10 → 20
   git commit -am "Increase experiment traffic to 20%"
   git push origin main
   # Wait for ArgoCD to sync
   kubectl wait --for=condition=Synced applicationset experiments
   # Verify traffic changed in Ingress annotation
   ```

**Expected Outcome:**
- Synced-mode experiments stay under Git/ArgoCD control
- Cannot be modified via Expo (no Experiment CR)
- Changes require Git commits

---

## Test 8.2: Dynamic-Mode Expo Reconciliation

**Goal:** Verify Expo manages dynamic-mode experiments and creates underlying Deployment

**Setup:**
```bash
# Create a dynamic-mode Experiment CR
kubectl apply -f - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-payment-flow
  namespace: default
spec:
  branch: feature/payment-flow
  workloadType: Deployment
  replicas: 2
  traffic: split
  trafficPercent: 15
  host: api.example.local
  ttl: "24h"
EOF
```

**Test Steps:**

1. **Verify Experiment CR exists**
   ```bash
   kubectl get experiment experiment-dyn-payment-flow
   # Should show experiment in Active state
   ```

2. **Verify Expo created the Deployment**
   ```bash
   kubectl get deployment -l experiment-name=payment-flow
   # Should see: experiment-dyn-payment-flow Deployment
   ```

3. **Verify ownership labels**
   ```bash
   kubectl get experiment experiment-dyn-payment-flow \
     -o jsonpath='{.metadata.labels.managed-by}'
   # Should output: expo
   ```

4. **Verify pods are ready**
   ```bash
   kubectl get pod -l experiment-name=payment-flow
   # Should show 2 pods Ready
   ```

5. **Verify traffic splitting is active**
   ```bash
   kubectl get ingress -l experiment-name=payment-flow
   # Should see canary ingress with weight annotation
   ```

**Expected Outcome:**
- Experiment CR is created and tracked by Expo
- Deployment is created with Expo labels
- Traffic splitting works via Ingress
- Expo owns the full lifecycle

---

## Test 8.3: Live Traffic Dial Adjustment

**Goal:** Verify dynamic-mode traffic can be adjusted in real-time via kubectl patch

**Prerequisites:**
- Dynamic-mode experiment running from Test 8.2

**Test Steps:**

1. **Establish baseline traffic**
   ```bash
   # Verify current traffic percent
   kubectl get experiment experiment-dyn-payment-flow \
     -o jsonpath='{.spec.trafficPercent}'
   # Should show: 15
   ```

2. **Adjust traffic to 50%**
   ```bash
   kubectl patch experiment experiment-dyn-payment-flow \
     -p '{"spec":{"trafficPercent":50}}'
   ```

3. **Verify change applied immediately**
   ```bash
   kubectl get experiment experiment-dyn-payment-flow \
     -o jsonpath='{.spec.trafficPercent}'
   # Should show: 50 immediately
   ```

4. **Verify Ingress weight is updated**
   ```bash
   kubectl get ingress -l experiment-name=payment-flow -o yaml | grep -A 2 "canary-weight"
   # Should show: 50
   ```

5. **Monitor traffic shift (requires load testing)**
   ```bash
   # In a separate terminal, send traffic and monitor error rates
   # Error rate should remain stable during traffic shift
   ```

**Expected Outcome:**
- Traffic changes are reflected immediately
- Ingress weights are updated by Expo
- No downtime during traffic adjustment
- Smooth traffic shift with no errors

---

## Test 8.4: TTL Expiry and Auto-Cleanup

**Goal:** Verify dynamic-mode experiments auto-cleanup when TTL expires

**Setup:**
```bash
# Create experiment with 2-minute TTL (for testing)
kubectl apply -f - <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-ttl-test
  namespace: default
spec:
  branch: feature/ttl-test
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: "2m"  # 2 minutes for testing
EOF
```

**Test Steps:**

1. **Verify experiment created**
   ```bash
   kubectl get experiment experiment-dyn-ttl-test
   # Should show experiment
   ```

2. **Record creation time**
   ```bash
   kubectl get experiment experiment-dyn-ttl-test \
     -o jsonpath='{.metadata.creationTimestamp}'
   # Note the timestamp
   ```

3. **Wait 2.5 minutes**
   ```bash
   sleep 150  # 2.5 minutes
   ```

4. **Verify experiment is disabled/deleted**
   ```bash
   kubectl get experiment experiment-dyn-ttl-test
   # Should show: "Not found" or status.enabled=false
   ```

5. **Verify Deployment is still present but marked for cleanup**
   ```bash
   kubectl get deployment -l experiment-name=ttl-test
   # May still exist for grace period but marked for deletion
   ```

6. **Verify resources are eventually cleaned up**
   ```bash
   sleep 60  # Wait for grace period
   kubectl get deployment -l experiment-name=ttl-test
   # Should eventually show: No resources found
   ```

**Expected Outcome:**
- TTL is respected (2 minutes)
- Experiment auto-disables when TTL expires
- Deployment is cleaned up after grace period
- No manual cleanup required

---

## Common Checks for All Tests

After each test, verify:

```bash
# 1. Experiment resource exists and is in correct state
kubectl describe experiment <name>

# 2. Underlying Deployment exists with correct labels
kubectl get deployment -l experiment-name=<branch> -o wide

# 3. Pods are healthy
kubectl logs -l experiment=true --tail=50

# 4. No errors in controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | tail -20

# 5. Traffic routing is configured (if traffic mode != none)
kubectl get ingress -l experiment=true
```

---

## Test Execution

**Run all E2E tests:**
```bash
make test-e2e
```

**Run specific E2E test:**
```bash
make test-e2e TEST=TestSyncedModeIntegration
```

**Run with verbose output:**
```bash
make test-e2e VERBOSE=true
```

---

## Troubleshooting

**Test timeout:** Increase `Eventually` timeout in test code
```go
Eventually(func() error {
    // check condition
}, 5*time.Minute).Should(Succeed())  // Increase from 1m
```

**Experiment not reconciling:** Check controller logs
```bash
kubectl logs -n expo-system deployment/expo-controller-manager -f
```

**Traffic not splitting:** Verify Ingress controller installed
```bash
kubectl get deployment -n ingress-nginx
```

**Cleanup not working:** Check Experiment status
```bash
kubectl describe experiment <name>
# Look for status.phase and status.message
```

---

## Success Criteria

All E2E tests pass when:
1. Synced-mode stays under Git/GitOps control
2. Dynamic-mode is fully controlled by Expo
3. Traffic adjustments work in real-time for dynamic mode
4. TTL cleanup works automatically
5. No errors in controller or test logs
6. All resources are properly labeled and owned
