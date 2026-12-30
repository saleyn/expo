# Checkout Team Experiments

This directory contains experiments owned and maintained by the Checkout team.

## Team Information

- **Team:** Checkout
- **Slack:** #checkout-team
- **On-Call:** checkout-oncall@company.com
- **Lead:** jane.smith@company.com
- **Git Owners:** @checkout-team (see CODEOWNERS)

## Active Experiments

| Name | Branch | Status | Traffic | Started | Expires |
|------|--------|--------|---------|---------|---------|
| experiment-dyn-payment-gateway-v2 | feature/payment-gateway-v2 | Canary | 10% | 2026-12-20 | 2026-12-27 |
| experiment-dyn-shipping-optimizer | feature/shipping-opt | Dev | None | 2026-12-18 | 2026-12-25 |

## Experiment Workflow

### 1. Creating an Experiment

Create a new feature branch and add a short experiment file. Namespace, mode,
workload type, replicas, `traffic: none` and `disableOnMerge` come from
`config/globals.yaml`, so the file holds only what differs:

```bash
git checkout -b feature/my-feature
cat > experiments/checkout/my-feature.yaml <<EOF
# Owner: checkout team
branch: feature/my-feature     # name: experiment-dyn-my-feature
ttl: 7d
config:
  LOG_LEVEL: debug
EOF

expo lint experiments/checkout/my-feature.yaml
git add experiments/checkout/my-feature.yaml
git commit -m "Add my-feature experiment"
git push origin feature/my-feature
```

### 2. Monitoring

```bash
# List running experiments
expo list -n production

# Watch specific experiment
kubectl get experiment experiment-dyn-my-feature -n production -w

# View pod logs
kubectl logs -n production -l experiment-name=experiment-dyn-my-feature -f

# Check metrics
# See dashboard: https://grafana.internal/d/checkout
```

### 3. Traffic Adjustment

```bash
# First set traffic: split, trafficPercent: 10 and host: in the experiment file, and
# merge it. Argo CD ignores later changes of trafficPercent only, and would revert
# expo set-traffic --mode.

# Monitor for 2-4 hours, then increase
expo set-traffic experiment-dyn-my-feature --percent 20 -n production

# Continue monitoring, then full rollout. Over 20%, the operator must raise the
# host's traffic budget first (docs/api.md, "Traffic budget of a host")
expo set-traffic experiment-dyn-my-feature --percent 100 -n production

# After validation, merge to main
```

### 4. Cleanup

Automatic: When PR is merged, experiment auto-disables (via `disableOnMerge: true`)

Manual: `expo disable experiment-dyn-my-feature --force -n production`

To remove the experiment, delete its file; Argo CD prunes it.

## Pre-Commit Checklist

Before creating an experiment, verify:

- [ ] Code reviewed and approved
- [ ] Unit tests pass locally
- [ ] Integration tests pass
- [ ] Metrics dashboard created
- [ ] Baseline metrics collected
- [ ] Team communication scheduled
- [ ] Rollback plan documented
- [ ] On-call notified

## Testing in Stages

### Stage 1: Development (Isolated)
```yaml
traffic: none
replicas: 1
ttl: 3d
```

### Stage 2: Staging Validation
```yaml
traffic: none  # Still isolated
replicas: 1
ttl: 3d
```

### Stage 3: Production Canary
```yaml
traffic: split
trafficPercent: 10
replicas: 2
ttl: 7d
```

### Stage 4: Progressive Rollout
```yaml
traffic: split
trafficPercent: 20  # Increase via patch; the default limit of a host
replicas: 2
ttl: 7d
```

## Configuration Management

### Team Defaults

Repository-wide defaults live in [config/globals.yaml](../../config/globals.yaml).
A `config` map in an experiment file replaces the global one as a whole, so
list every variable the experiment needs:

```yaml
config:
  LOG_LEVEL: info
  CHECKOUT_VERSION: "2"     # Team-specific
  PAYMENT_TIMEOUT: "30"     # Team-specific
```

To share defaults among several checkout experiments, put them in one file with
a `globals` block and an `experiments` list; see the
[Experiment File Reference](../../../../docs/experiment-file.md#globals).

### Sensitive Configuration

For secrets (API keys, etc.):

```bash
# Store in Kubernetes secret
kubectl create secret generic my-feature-secrets \
  --from-literal=api-key=$SECRET_KEY \
  -n production

# Reference in experiment (must be pre-created)
# Not recommended in YAML - use direct kubectl
```

## Common Issues

### Experiment stuck in Pending
```bash
kubectl describe experiment experiment-dyn-my-feature -n production
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### Traffic not splitting
- Verify NGINX Ingress is running: `kubectl get deployment -n ingress-nginx`
- Check Ingress created: `kubectl get ingress experiment-dyn-my-feature-canary -n production`
- Verify host in experiment spec

### Pods not ready
```bash
kubectl describe pod -n production -l experiment-name=experiment-dyn-my-feature
kubectl logs -n production -l experiment-name=experiment-dyn-my-feature --tail=50
```

## Monitoring and Alerts

### Key Metrics to Watch

1. **Error Rate** - Should be < 1% above baseline
2. **Latency (p99)** - Should be < 1.5x baseline
3. **CPU/Memory** - Should be < 2x per-pod baseline
4. **Conversion Rate** - Business metric shouldn't drop

### Grafana Dashboard

Dashboard available at: https://grafana.internal/d/checkout

Default panels:
- Error rate by endpoint
- Latency percentiles
- CPU/Memory usage
- Request rate

### Alert Rules

Alerts trigger if:
- Error rate > 2% for 5 minutes
- p99 latency > 500ms for 10 minutes
- Pod CPU > 1 CPU for 10 minutes

Contact: checkout-oncall@company.com

## Code Review Guidelines

For checkout team experiment PRs:

1. **Experiment owner** reviews YAML syntax
2. **Platform team** reviews infrastructure impact
3. **QA** verifies test plan
4. **On-call** reviews rollback procedure

Approval required from: `@checkout-team`, `@platform-team`

## Related Documentation

- [Best Practices](../../../../docs/best-practices.md) - Team workflows
- [CLI Reference](../../../../docs/cli.md) - expo commands
- [Troubleshooting](../../../../docs/troubleshooting.md) - Common issues
- [Deployment Guide](../../../../docs/deployment.md) - Infrastructure setup

## Questions?

Slack: #checkout-team
Email: checkout-team@company.com
