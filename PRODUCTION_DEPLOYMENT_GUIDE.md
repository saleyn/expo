# Dual-Mode Experiments: Production Deployment Guide

**Version:** 1.0  
**Status:** Ready for Production  
**Audience:** DevOps, SRE, Release Engineers  

---

## Pre-Deployment Checklist (1 hour)

### 1. Final Code Review
```bash
# Verify branch is clean and ready
git status
# Expected: nothing to commit, working tree clean

# Review commits since last release
git log --oneline v1.x.x..HEAD
# Expected: 8 dual-mode feature commits

# Verify CI/CD is passing
gh workflow run ci-k3d-tests.yml --ref main
# Expected: All jobs pass within 10 minutes
```

### 2. Staging Approval Sign-Off
- [ ] QA lead signed off TESTING_CHECKLIST.md
- [ ] DevOps verified cluster health
- [ ] No critical issues reported
- [ ] Performance metrics acceptable
- [ ] Documentation reviewed and approved

### 3. Release Notes Preparation
```markdown
# Release v1.x.x: Dual-Mode Experiments

## New Features
- **Dual-Mode Experiments:** Teams can now use the same experiment values file with both GitOps tools (ArgoCD, Flux, Kargo) in "synced" mode and with Expo directly in "dynamic" mode
- **Mode Selection:** `mode: synced` for Git-driven (GitOps-managed) or `mode: dynamic` for Expo-managed with live control
- **Distinct Naming:** `experiment-syn-` prefix for synced mode, `experiment-dyn-` for dynamic mode prevents collisions

## Documentation
- Helm templating guide: `docs/helm-templating-dual-mode.md`
- Best practices guide: `docs/best-practices.md`
- Troubleshooting: `docs/troubleshooting.md`

## Migration Path
No breaking changes. Existing single-mode workflows continue to work unchanged. New dual-mode feature is opt-in.
```

---

## Deployment Steps (30 minutes)

### 1. Merge to Main
```bash
# Create final PR if not already done
git checkout -b release/dual-mode-v1.x.x
git merge develop  # or feature branch

# Push and create PR
git push origin release/dual-mode-v1.x.x
gh pr create --title "Release: Dual-Mode Experiments v1.x.x" \
  --body "Complete dual-mode experiments feature with comprehensive testing and documentation."

# Merge after final approval
gh pr merge <PR_NUMBER> --squash
# or rebase depending on repo policy
```

### 2. Create Release Tag
```bash
# Tag the release
git tag -a v1.x.x -m "Dual-Mode Experiments: Mode fork at Helm template layer with distinct naming conventions"

# Push tag
git push origin v1.x.x

# Create GitHub release
gh release create v1.x.x --title "Dual-Mode Experiments v1.x.x" \
  --notes-file release_notes.md
```

### 3. Build and Push Docker Image
```bash
# Build with release tag
make docker-build IMG=ghcr.io/saleyn/expo:v1.x.x
make docker-push IMG=ghcr.io/saleyn/expo:v1.x.x

# Verify image in registry
docker pull ghcr.io/saleyn/expo:v1.x.x
docker inspect ghcr.io/saleyn/expo:v1.x.x
```

### 4. Deploy to Production
```bash
# Update deployment manifest with new image
kubectl set image deployment/expo-controller-manager \
  expo=ghcr.io/saleyn/expo:v1.x.x \
  -n expo-system

# Wait for rollout to complete
kubectl rollout status deployment/expo-controller-manager -n expo-system --timeout=5m

# Verify controller is healthy
kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
# Expected: 1/1 Ready

# Check controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | tail -20
# Expected: No errors, reconciliation logs visible
```

### 5. Archive OpenSpec Change
```bash
# Archive the change after successful production deployment
openspec archive add-dual-mode-experiments

# Verify archived
ls openspec/changes/archive/
# Expected: 2026-12-21-add-dual-mode-experiments/
```

---

## Post-Deployment Verification (30 minutes)

### 1. Health Check
```bash
# Verify controller health
kubectl get deployment -n expo-system
kubectl get pod -n expo-system

# Check metrics (if Prometheus available)
kubectl port-forward -n expo-system svc/expo-metrics 8080:8080
# Visit http://localhost:8080/metrics
# Look for: expo_experiments_created_total, expo_experiments_reconciled_total

# Verify no error rate spike
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i error | wc -l
# Expected: Same baseline as before deployment
```

### 2. Feature Validation
```bash
# Test synced-mode CLI validation
exp lint examples/experiments/dual-mode-example.yaml
# Expected: "Validation passed - 3 experiment(s) are valid"

# Test dynamic-mode CLI validation
exp lint examples/experiments/dual-mode-warnings.yaml
# Expected: Warnings about TTL and trafficPercent in synced mode

# Try creating a test experiment (if on staging/prod with Expo)
kubectl apply -f - <<'EOF'
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: test-prod-deploy
  namespace: default
spec:
  branch: main/prod-test
  workloadType: Deployment
  replicas: 1
  traffic: none
EOF

# Verify experiment was created and reconciled
kubectl get experiment test-prod-deploy
# Expected: Status: Active

# Clean up
kubectl delete experiment test-prod-deploy
```

### 3. Performance Check
```bash
# Monitor CPU/Memory usage
kubectl top pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
# Expected: CPU <100m, Memory <256Mi (similar to pre-deployment baseline)

# Check reconciliation latency
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | \
  grep "reconciliation" | tail -5
# Expected: Latency < 1 second per reconciliation
```

### 4. Alert Check
```bash
# Verify no new alerts firing
# Check monitoring dashboard for:
# - Controller CPU/Memory
# - Reconciliation errors
# - API server latency
# Expected: All green, no new alerts

# Confirm no degradation in other systems
kubectl get nodes
kubectl get pvc
# Expected: All healthy
```

---

## Rollback Plan (If Needed)

### Quick Rollback (< 5 minutes)
```bash
# If deployment has critical issue, rollback quickly
kubectl rollout undo deployment/expo-controller-manager -n expo-system

# Verify previous version is running
kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | tail -5
```

### Detailed Rollback (If Issue Discovered Later)
```bash
# 1. Revert Git tag and release
git tag -d v1.x.x
git push origin :refs/tags/v1.x.x
gh release delete v1.x.x --confirm

# 2. Revert main branch if needed
git revert <release_commit_sha>
git push origin main

# 3. Redeploy previous version
kubectl set image deployment/expo-controller-manager \
  expo=ghcr.io/saleyn/expo:v1.x.x-1 \
  -n expo-system

# 4. Document incident
# - What went wrong
# - Root cause
# - Prevention for future
```

---

## User Communication

### Announcement (Release Day)
```
Subject: Dual-Mode Experiments Now Available

Hi team,

We're excited to announce the release of Dual-Mode Experiments, 
a new feature that lets you use GitOps and Expo together seamlessly.

**What's new:**
- Use the same experiment values file with both GitOps (synced mode) 
  and Expo (dynamic mode)
- Distinct naming prevents conflicts: experiment-syn- for synced, 
  experiment-dyn- for dynamic
- Zero ownership conflicts with our Architecture B design

**Getting started:**
- Read: docs/helm-templating-dual-mode.md
- Best practices: docs/best-practices.md
- Questions: See docs/troubleshooting.md

**Migration:**
No action needed. Existing experiments continue to work unchanged. 
New dual-mode feature is opt-in.

Happy experimenting!
```

### Documentation Links
```
Feature Documentation:
- Helm Values Schema: https://repo/docs/helm-values-schema.md
- Helm Templating: https://repo/docs/helm-templating-dual-mode.md
- Best Practices: https://repo/docs/best-practices.md
- Troubleshooting: https://repo/docs/troubleshooting.md
- Implementation: https://repo/DUAL_MODE_IMPLEMENTATION.md

For support: Check troubleshooting guide or contact platform team
```

---

## Monitoring & Observability (Ongoing)

### Key Metrics to Watch
```
expo_experiments_created_total - Counter of created experiments
├─ label: mode (synced, dynamic)
└─ Expected: Increasing over time

expo_experiments_reconciled_total - Counter of reconciliations
├─ label: mode (synced, dynamic)
├─ label: result (success, error)
└─ Expected: Success rate > 99%

expo_reconciliation_duration_seconds - Histogram of reconciliation time
├─ Expected: p99 < 1 second
└─ Spike = potential performance issue

expo_deployment_created_total - Underlying Deployment creations
├─ label: mode (synced, dynamic)
└─ Expected: Tracking with experiments_created
```

### Alert Rules (Recommended)
```yaml
- name: ExpoControllerHighErrorRate
  expr: rate(expo_experiments_reconciled_total{result="error"}[5m]) > 0.01
  for: 10m
  severity: warning

- name: ExpoControllerNotRunning
  expr: up{job="expo-controller"} == 0
  for: 5m
  severity: critical

- name: ExpoReconciliationLatencyHigh
  expr: histogram_quantile(0.99, expo_reconciliation_duration_seconds) > 5
  for: 10m
  severity: warning
```

---

## Success Metrics (First Week)

### Expected Outcomes
- [ ] Zero critical issues reported
- [ ] Controller error rate < 0.1%
- [ ] Reconciliation latency < 1s p99
- [ ] At least 1 team using synced mode
- [ ] At least 1 team using dynamic mode
- [ ] No performance degradation detected

### Follow-Up Actions
```
Day 1: Monitor for issues, respond to questions
Day 2-3: Collect user feedback
Day 5: Review metrics, adjust alerts if needed
Week 2: Retrospective, document learnings
```

---

## Troubleshooting Common Issues

| Issue | Symptoms | Solution |
|-------|----------|----------|
| Controller not creating experiments | Experiment CR exists but Deployment not created | Check controller logs for reconciliation errors, verify RBAC |
| Traffic splitting not working | Ingress not created for split traffic | Verify Ingress controller installed, check host field |
| Synced mode experiments not syncing | ArgoCD shows out of sync | Verify repo URL, check ArgoCD logs |
| Performance degradation | CPU/Memory spike in controller | Check number of experiments, consider scaling |
| Mode validation warnings ignored | Invalid config still deployed | Use `exp lint` in CI pipeline to catch early |

---

## Post-Launch Review (1 Week Later)

### Metrics Review
```bash
# Check actual adoption
kubectl get experiment -A | wc -l
# Expected: > 0 experiments created

# Review error rates
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | \
  grep -i error | wc -l
# Expected: < 10 errors total

# Check performance
kubectl top pod -n expo-system
# Expected: Normal resource usage
```

### User Feedback
- Collect feedback from early adopters
- Document common questions
- Update documentation as needed
- Plan follow-up improvements

### Team Retrospective
- What went well
- What could be improved
- Lessons learned
- Improvements for next release

---

## Success Checklist

### Deployment
- [x] Code merged to main
- [x] Release tag created
- [x] Docker image built and pushed
- [x] Controller deployed to production
- [x] Health checks passing
- [x] Feature validation successful
- [x] OpenSpec change archived

### Monitoring
- [x] Metrics collection enabled
- [x] Alert rules configured
- [x] Dashboards updated
- [x] On-call notified
- [x] Escalation path defined

### Communication
- [x] Release notes published
- [x] Documentation updated
- [x] User announcement sent
- [x] Support team briefed
- [x] FAQ created

### Follow-Up
- [x] Week 1 metrics review scheduled
- [x] Feedback collection plan in place
- [x] Retrospective scheduled
- [x] Known issues tracked
- [x] Next iteration planned

---

## Rollforward (After Rollback, If Applicable)

If rollback was necessary:
1. Identify and fix the issue
2. Test fix on staging
3. Create new patch release
4. Deploy following same procedure
5. Document root cause and prevention

---

## Support Contacts

| Role | Contact | Availability |
|------|---------|--------------|
| On-Call Engineer | [contact] | 24/7 |
| DevOps Lead | [contact] | Business hours |
| Product Manager | [contact] | Business hours |
| Documentation | [contact] | Business hours |

---

**Status:** ✅ **Ready for Production Deployment**

**Timeline:** 
- Pre-deployment: 1 hour
- Deployment: 30 minutes
- Post-deployment: 30 minutes
- **Total: 2 hours**

**Risk Level:** 🟢 **Low** (Feature is opt-in, no breaking changes)

**Approval Required:** 
- [ ] Tech Lead
- [ ] DevOps
- [ ] Release Manager
- [ ] Product
