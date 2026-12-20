# Troubleshooting Guide

Solutions to common issues when using Expo.

## Experiment Status Issues

### Experiment stuck in Pending

**Symptom:** Experiment shows `status.phase = Pending` but nothing progresses

**Check 1: Controller is running**
```bash
kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# Check logs for errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i error
```

**Check 2: RBAC permissions**
```bash
# Verify service account permissions
kubectl auth can-i create deployments \
  --as=system:serviceaccount:expo-system:expo-controller-manager
```

**Check 3: Resource constraints**
```bash
# Check if pod has sufficient resources
kubectl describe experiment <name> -n <namespace>

# Look for events indicating resource issues
kubectl get events -n <namespace> | grep experiment
```

**Solution:**
- Restart controller: `kubectl rollout restart deployment/expo-controller-manager -n expo-system`
- Check cluster resources: `kubectl top nodes`
- Increase controller resources if needed

### Experiment in Failed state

**Symptom:** Experiment shows `status.phase = Failed` with error message

**Common causes and solutions:**

```bash
# 1. Check the error message
kubectl get experiment <name> -o jsonpath='{.status.message}'

# 2. Check conditions for details
kubectl get experiment <name> -o jsonpath='{.status.conditions}'

# 3. Check if ConfigMap creation failed
kubectl get configmap experiment-<name>-config
```

**ConfigMap creation failed**
- Check config size: 1MB limit per ConfigMap
- Check for invalid YAML in `config` field
- Verify namespace exists

**Deployment/StatefulSet creation failed**
- Check image is accessible: `kubectl describe deployment experiment-<name>`
- Verify ServiceAccount has pod creation permissions
- Check for resource quota issues

**Traffic routing failed**
- Verify NGINX Ingress is installed: `kubectl get deployment -n ingress-nginx`
- Check if host is already in use: `kubectl get ingress | grep <host>`
- Verify traffic mode is valid (none/split/all)

### Pods not getting ready

**Symptom:** Experiment shows `status.podsReady = 0/X` for extended period

**Check pod status**
```bash
# List experiment pods
kubectl get pod -l experiment=<experiment-name>

# Check pod events
kubectl describe pod -l experiment=<experiment-name>

# Check pod logs
kubectl logs -l experiment=<experiment-name> --tail=50
```

**Common issues:**

| Issue | Solution |
|-------|----------|
| ImagePullBackOff | Verify image exists and is accessible |
| CrashLoopBackOff | Check application logs, fix configuration |
| Pending | Insufficient resources, check node capacity |
| NodeNotReady | Check node status: `kubectl get nodes` |
| NetworkPolicy | Verify network policies allow pod creation |

## Traffic Routing Issues

### Canary traffic not splitting

**Symptom:** All traffic goes to production, experiment gets 0%

**Check Service creation**
```bash
# Verify service was created
kubectl get svc experiment-<name>-svc

# Check service endpoints
kubectl get endpoints experiment-<name>-svc
```

**Check Ingress**
```bash
# Verify ingress was created
kubectl get ingress experiment-<name>-ingress

# Check NGINX annotations
kubectl get ingress experiment-<name>-ingress -o yaml | grep -A5 canary
```

**Check NGINX Ingress Controller**
```bash
# Verify NGINX is running
kubectl get deployment -n ingress-nginx

# Check NGINX logs for routing errors
kubectl logs -n ingress-nginx -l app.kubernetes.io/name=nginx-ingress
```

**Solution:**
- Ensure traffic mode is set to `split`: `kubectl get experiment <name> -o jsonpath='{.spec.traffic}'`
- Verify host name matches: `kubectl get ingress -o yaml | grep host`
- Increase traffic percentage: `exp set-traffic <name> --percent 50`

### "all" mode not load balancing

**Symptom:** Only production pods get traffic, experiment pods ignored

**Check Service selector**
```bash
# Get production service selector
kubectl get svc -n <namespace> -o jsonpath='{.items[0].spec.selector}'

# Check if experiment pods have matching labels
kubectl get pod -l experiment=<experiment-name> -o jsonpath='{.items[0].metadata.labels}'
```

**Check Service endpoints**
```bash
# Should include both production and experiment pods
kubectl get endpoints -n <namespace> <service-name>
```

**Solution:**
- Verify experiment has matching labels for production selector
- Restart production service to pick up new endpoints
- Check if Pod Disruption Budgets are limiting pods

## Cleanup and TTL Issues

### Experiment not cleaning up after TTL

**Symptom:** Experiment past TTL expiration but still running

**Check 1: TTL Configuration**
```bash
# Verify TTL is set
kubectl get experiment <name> -o jsonpath='{.spec.ttl}'

# Check creation time
kubectl get experiment <name> -o jsonpath='{.metadata.creationTimestamp}'

# Calculate if expired
# TTL + creationTime = expiration time
```

**Check 2: Controller is processing TTL**
```bash
# Check logs for TTL handling
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i ttl
```

**Check 3: Experiment enabled status**
```bash
# TTL auto-disable sets enabled=false
kubectl get experiment <name> -o jsonpath='{.spec.enabled}'

# If false but status.phase != Disabled, controller may be stuck
```

**Solution:**
- Restart controller: `kubectl rollout restart deployment/expo-controller-manager -n expo-system`
- Manually disable: `exp disable <name> --force`
- Check controller logs for errors

### Resources not being deleted on disable

**Symptom:** Set `enabled: false` but pods/services still exist

**Check 1: Confirm disabled**
```bash
kubectl get experiment <name> -o jsonpath='{.spec.enabled}'
```

**Check 2: Check cleanup status**
```bash
# Look for cleanup message
kubectl get experiment <name> -o jsonpath='{.status.message}'
```

**Check 3: Manual verification**
```bash
# List all experiment resources
kubectl get pod,svc,ingress,configmap,deployment,statefulset \
  -l experiment-name=<name>
```

**Solution:**
- Force delete resources: `kubectl delete -l experiment-name=<name>`
- Check for finalizers blocking deletion: `kubectl get experiment <name> -o jsonpath='{.metadata.finalizers}'`
- Restart controller and try again

## Webhook Issues

### Webhook events not being received

**Symptom:** Branch deleted but experiment not disabled

**Check 1: Git provider webhook**
```bash
# GitHub: Settings → Webhooks → Recent Deliveries
# GitLab: Admin → System Hooks → View details
# Gitea: Repository → Settings → Webhooks

# Look for failed deliveries (red X)
```

**Check 2: Controller webhook endpoint**
```bash
# Verify service is running
kubectl get svc -n expo-system expo-webhook-service

# Test endpoint accessibility
kubectl port-forward -n expo-system \
  svc/expo-webhook-service 8443:443

curl -k https://localhost:8443/health
```

**Check 3: Controller logs**
```bash
# Look for webhook errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  | grep -i webhook

# Enable debug logging
kubectl set env deployment/expo-controller-manager \
  -n expo-system \
  LOG_LEVEL=debug
```

**Solution:**
- Verify webhook URL in git provider matches service endpoint
- Check firewall/network policies allow external access
- Regenerate webhook secret if needed
- Test webhook delivery manually from git provider

### Webhook signature verification failing

**Symptom:** Webhook received but events ignored (401 Unauthorized)

**Check webhook secret**
```bash
# Get current secret
kubectl get secret -n expo-system github-webhook-secret \
  -o jsonpath='{.data.secret}' | base64 -d
```

**Compare with git provider**
- GitHub: Settings → Webhooks → Your webhook → Secret
- GitLab: Admin → System Hooks → Secret token
- Gitea: Repository → Settings → Webhooks → Secret

**If mismatch:**
```bash
# Regenerate secret
kubectl delete secret -n expo-system github-webhook-secret
kubectl create secret generic github-webhook-secret \
  --from-literal=secret=$(openssl rand -hex 32) \
  -n expo-system

# Update git provider with new secret
```

## Performance Issues

### High CPU/Memory usage

**Symptom:** Controller pod consuming excessive resources

**Check resource usage**
```bash
# View current usage
kubectl top pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# View over time
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep -i 'memory\|cpu'
```

**Check for excessive reconciliation**
```bash
# Count reconciliations
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep -c 'Reconciling Experiment'
```

**Common causes:**
- Too many experiments (> 1000) - consider sharding
- Tight reconciliation loops - check for conflicting experiments
- Large ConfigMaps - consolidate configuration
- Memory leaks - check controller version

**Solution:**
```bash
# Increase resource limits
kubectl set resources deployment/expo-controller-manager \
  -n expo-system \
  --limits=cpu=2,memory=2Gi \
  --requests=cpu=500m,memory=512Mi

# Check for newer controller version
# Delete problematic experiments to reduce load
```

### Slow experiment creation

**Symptom:** Takes > 30 seconds for experiment to reach Running status

**Check reconciliation time**
```bash
# Time between creation and Running
kubectl get event -n <namespace> | grep experiment
```

**Check for bottlenecks**
```bash
# - ConfigMap creation speed
# - Deployment/StatefulSet creation
# - Ingress creation (for split mode)

# Measure each step in logs
kubectl logs -n expo-system deployment/expo-controller-manager | tail -100
```

**Solution:**
- Reduce ConfigMap data size
- Remove unnecessary traffic modes
- Scale up controller resources
- Check cluster resource availability

## Common Error Messages

### "Canary conflict: host already in use"

**Cause:** Another experiment is using the same hostname

**Solution:**
```bash
# Find conflicting experiment
kubectl get experiments --all-namespaces -o yaml | \
  grep -B5 "host: <your-host>"

# Either:
# 1. Use different hostname
# 2. Disable existing experiment first
# 3. Wait for existing experiment to complete
```

### "Failed to reconcile ConfigMap"

**Cause:** ConfigMap size > 1MB, or invalid data

**Solution:**
```bash
# Reduce config size
# Split large configs across multiple ConfigMaps
# Remove unnecessary keys

# Check actual size
kubectl get experiment <name> -o yaml | \
  grep -A50 'config:' | wc -c
```

### "Experiment not targeted for this cluster"

**Cause:** `targetClusters` doesn't include current cluster

**Solution:**
```bash
# Check cluster name
kubectl get configmap -n expo-system cluster-info -o yaml

# Verify experiment targetClusters
kubectl get experiment <name> -o yaml | grep -A5 targetClusters

# Either:
# 1. Add current cluster to targetClusters
# 2. Update cluster name to match
```

## Getting Help

### Collect diagnostics

```bash
#!/bin/bash
# Collect debugging information
mkdir expo-diagnostics

# Controller state
kubectl get all -n expo-system -o yaml > expo-diagnostics/controller.yaml

# Experiment state
kubectl get experiments -A -o yaml > expo-diagnostics/experiments.yaml

# Recent events
kubectl get events -A --sort-by='.lastTimestamp' \
  > expo-diagnostics/events.txt

# Controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  --tail=1000 > expo-diagnostics/controller-logs.txt

# Webhook logs if available
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep webhook > expo-diagnostics/webhook-logs.txt

tar czf expo-diagnostics.tar.gz expo-diagnostics/
```

### Enable debug logging

```bash
# Temporarily enable debug
kubectl set env deployment/expo-controller-manager \
  -n expo-system \
  LOG_LEVEL=debug

# Reproduce issue
# Collect logs: kubectl logs -n expo-system deployment/expo-controller-manager

# Restore normal logging
kubectl set env deployment/expo-controller-manager \
  -n expo-system \
  LOG_LEVEL=info
```

### Report issues

Include:
- Experiment YAML
- Controller logs (last 1000 lines)
- Status conditions
- Kubernetes version
- Expo version

---

## See Also

- [Deployment Guide](deployment.md) - Setup help
- [CLI Reference](cli.md) - Command usage
- [Best Practices](best-practices.md) - Prevention strategies
