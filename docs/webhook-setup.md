# Git Webhook Integration

Expo automatically disables experiments when their associated branches are deleted or merged using git webhooks.

## Supported Providers

- **GitHub** - Native webhook support
- **GitLab** - Push and PR events
- **Gitea** - Self-hosted git support

## How It Works

### Branch Deletion
When you delete a feature branch:
1. Git provider sends webhook event to controller
2. Controller finds all experiments matching that branch
3. Experiments are automatically disabled and cleaned up
4. No manual intervention needed

### Branch Merge/Close
When a PR is merged:
1. Git provider sends PR closed event
2. Controller checks experiments with `disableOnMerge: true`
3. Matching experiments are automatically disabled
4. Useful for cleaning up after feature completion

## Setup

### Prerequisites

- Kubernetes controller deployed with webhook port exposed
- Network access from git provider to controller
- Secret for webhook signature verification

### GitHub Setup

1. **Create a webhook secret:**
   ```bash
   kubectl create secret generic github-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

2. **Configure webhook in GitHub:**
   - Go to Settings → Webhooks → Add webhook
   - Payload URL: `https://<controller-host>:8443/webhook/github`
   - Content type: `application/json`
   - Secret: (paste the secret from step 1)
   - Events: Send me everything
   - Active: ✓

3. **Update controller Deployment:**
   ```yaml
   env:
   - name: WEBHOOK_PORT
     value: "8443"
   - name: GITHUB_WEBHOOK_SECRET
     valueFrom:
       secretKeyRef:
         name: github-webhook-secret
         key: secret
   ```

### GitLab Setup

1. **Create a webhook secret:**
   ```bash
   kubectl create secret generic gitlab-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

2. **Configure webhook in GitLab:**
   - Go to Settings → Webhooks
   - URL: `https://<controller-host>:8443/webhook/gitlab`
   - Secret token: (paste the secret from step 1)
   - Trigger: Push events, Issues events
   - SSL verification: Enable

### Gitea Setup

1. **Create webhook in Gitea:**
   - Go to Repository → Settings → Webhooks
   - Target URL: `http://<controller-host>:8080/webhook/gitea`
   - HTTP Method: POST
   - POST Content Type: application/json
   - Trigger on: Push events
   - Active: ✓

## Experiment Configuration

### Auto-disable on Branch Deletion

By default, all experiments are disabled when their branch is deleted:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: checkout-v2
spec:
  branch: feature/checkout-v2
  # Automatically disabled when branch is deleted (default)
```

### Auto-disable on Merge

Optionally disable experiments when their PR is merged:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: payment-retry
spec:
  branch: feature/payment-retry
  disableOnMerge: true  # Auto-disable when PR is merged
```

### Custom Webhook Secret

For security, you can require webhook signature verification:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: auth-upgrade
spec:
  branch: feature/auth-upgrade
  gitProvider: github
  gitWebhookSecret: my-secret-key  # Verified by controller
```

## Workflow Examples

### Safe Feature Testing with Auto-cleanup

```bash
# 1. Create feature branch and experiment
git checkout -b feature/checkout-v2
exp create feature/checkout-v2 --traffic none

# 2. Test the feature
# ... make changes, run tests ...

# 3. Merge to main (experiment auto-disables)
git push origin feature/checkout-v2
# ... create and merge PR ...

# 4. Experiment is automatically cleaned up
```

### Progressive Canary with Manual Disable

```bash
# 1. Create canary experiment
exp create feature/payment-v2 --traffic split --percent 5

# 2. Test and monitor
# ... run monitoring ...

# 3. Option A: Increase traffic gradually
exp set-traffic payment-v2 --percent 50

# 4. Option B: Disable manually (or auto-on-merge)
exp disable payment-v2
```

### Multi-stage Rollout

```bash
# 1. Dev branch with isolated experiment
git checkout -b feature/db-opt
exp create feature/db-opt --traffic none

# 2. Merge to staging (experiment moves to staging cluster)
git push origin feature/db-opt
# ... PR review and merge ...

# 3. Test in staging (webhook disabled previous experiment)

# 4. Cherry-pick to production branch
git checkout -b feature/db-opt-prod
# ... manual testing ...
# Webhook auto-disables when branch is deleted
```

## Troubleshooting

### Webhook not triggering

1. **Check controller is running:**
   ```bash
   kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
   ```

2. **Verify webhook port is exposed:**
   ```bash
   kubectl port-forward -n expo-system svc/expo-webhook-service 8443:443
   ```

3. **Check git provider webhook logs:**
   - GitHub: Settings → Webhooks → Recent Deliveries
   - GitLab: Admin → System Hooks → View details
   - Gitea: Repository → Settings → Webhooks → View latest

4. **Enable debug logging:**
   ```bash
   kubectl set env deployment/expo-controller-manager \
     -n expo-system \
     LOG_LEVEL=debug
   ```

### Webhook signature verification failing

1. **Verify secret matches:**
   ```bash
   kubectl get secret github-webhook-secret -o jsonpath='{.data.secret}' | base64 -d
   ```

2. **Regenerate if needed:**
   ```bash
   kubectl delete secret github-webhook-secret -n expo-system
   kubectl create secret generic github-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

3. **Update git provider with new secret**

### Experiments not being disabled

1. **Check branch name matches:**
   ```bash
   kubectl get experiments -o jsonpath='{.items[*].spec.branch}'
   ```

2. **Verify webhook event was received:**
   ```bash
   kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep webhook
   ```

3. **Check RBAC permissions:**
   ```bash
   kubectl auth can-i update experiments --as=system:serviceaccount:expo-system:expo-controller-manager
   ```

## Security Considerations

### Signature Verification

Always use webhook signatures in production:

```bash
# Generate strong secret
openssl rand -hex 32

# Store securely
kubectl create secret generic webhook-secret \
  --from-literal=secret=<generated-secret> \
  -n expo-system
```

### Network Security

1. **Use HTTPS only:**
   - Configure TLS in controller
   - Validate certificates in git provider

2. **IP Whitelisting:**
   - Restrict webhook endpoints to git provider IPs
   - Use NetworkPolicy in Kubernetes

3. **Rate Limiting:**
   - Implement rate limiting on webhook endpoints
   - Prevent duplicate disable events

### Audit Trail

Track all webhook-triggered changes:

```bash
# View experiment status changes
kubectl get experiments -o jsonpath='{.items[*].status.message}'

# Check controller logs for webhook events
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i webhook
```

## Best Practices

1. **Always use `disableOnMerge`** for important features
2. **Test webhook delivery** with git provider's test button
3. **Monitor experiment lifecycle** with status watches
4. **Review auto-disable patterns** periodically
5. **Keep webhook secrets rotated** (at least annually)
6. **Document branch naming conventions** for teams

## See Also

- [CLI Reference](cli.md) - Manual experiment management
- [API Reference](api.md) - Experiment specification
- [Examples](../examples/experiments/README.md) - Configuration examples
- [Troubleshooting](troubleshooting.md) - Common issues
