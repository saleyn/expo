# Quick Start Guide

Get started with Expo in 10 minutes.

## Prerequisites

- kubectl configured for your cluster
- Expo controller deployed (`kubectl get pod -n expo-system`)
- expo CLI tool installed

## 1. Deploy Controller (5 min)

```bash
# Install the CRD, RBAC and controller from the latest release
kubectl apply -f https://github.com/saleyn/expo/releases/latest/download/install.yaml

# Verify running
kubectl get pod -n expo-system -w
```

## 2. Create Your First Experiment (2 min)

```bash
# Create isolated experiment
expo create feature/my-feature-branch

# Check status
expo list
expo get experiment-dyn-my-feature-branch
```

`expo list` shows when each experiment expires in the `EXPIRES` column, in local
time (`--utc` for UTC).
Use `--sort` to order the rows, for example `expo list --sort expires`.

## 3. Monitor (3 min)

```bash
# Watch experiment status
kubectl get experiments -w

# View controller logs
kubectl logs -n expo-system -f -l app.kubernetes.io/name=expo-controller-manager

# Check pods
kubectl get pod -l experiment-name=experiment-dyn-my-feature-branch
```

## Common Workflows

### Safe Testing
```bash
# Create with no user traffic (always creates a custom resource, i.e. dynamic)
expo create feature/checkout-v2 --traffic none

# Run tests
# After validation, disable
expo disable experiment-dyn-checkout-v2 --force
```

### Canary Deployment
```bash
# Start with 10% traffic
expo create feature/payment-v2 \
  --traffic split \
  --percent 10 \
  --host api.example.com

# Monitor for issues
# Increase traffic; more than 20% needs a higher traffic budget of the host
expo set-traffic experiment-dyn-payment-v2 --percent 20

# After validation, merge to main
```

By default the canaries on one host get at most 20% of its traffic together. See
[Traffic budget of a host](api.md#traffic-budget-of-a-host).

### Load Testing
```bash
# Experiment joins production pool
expo create feature/db-opt \
  --traffic all \
  --replicas 2

# Monitor performance
# After validation, cleanup
```

## Next Steps

- Read [CLI Reference](cli.md) for all commands
- Review [Best Practices](best-practices.md) for safe usage
- Check [Webhook Setup](webhook-setup.md) for auto-cleanup
- See [Examples](examples.md) for every example file
- Pick a [traffic backend](api.md#traffic-backends) for split mode: ingress-nginx or Gateway API
- Watch the experiments with [Metrics](metrics.md)
- Run one experiment across several services with [Tag propagation](tag-propagation.md)
