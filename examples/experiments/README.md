# Experiment Examples

This directory holds full `Experiment` manifests, with `apiVersion`, `kind` and
the `experiment-dyn-` name, for different use cases. They show the stored
object and work with plain `kubectl apply`. The `invalid-*` files show what
validation rejects.

You normally write the short experiment file instead, and `expo apply` or the
`expo-experiments` chart adds the rest. [`../apply/`](../apply/) has the same
scenarios in that format: `isolated.yaml`, `canary.yaml`, `pinned-canary.yaml`,
`shared-pool.yaml` and `multi-cluster.yaml`. The two dual-mode files here are
experiment files too, in the list form that the chart reads.

## Examples

### [isolated-experiment.yaml](isolated-experiment.yaml)
**Isolated experiments with no user traffic**

Best for:
- Testing new features safely
- Integration testing in production cluster
- Validating infrastructure changes
- Risk-free feature branch testing

Features:
- `traffic: none` mode
- Zero user impact
- Can coexist with other experiments
- Automatic cleanup after TTL

### [canary-experiment.yaml](canary-experiment.yaml)
**Gradual rollout with controlled traffic**

Best for:
- Progressive feature rollout
- Measuring impact before full deployment
- Gradual performance testing
- Quick rollback capability

Features:
- `traffic: split` mode, through a canary Ingress (nginx backend) or the
  production HTTPRoute (gateway backend); the file is the same for both
- Adjustable `trafficPercent` (0-100)
- Live traffic percentage adjustment
- Several canaries can share a hostname, within its
  [traffic budget](../../docs/api.md#traffic-budget-of-a-host) of 20% by default

### [pinned-canary-experiment.yaml](pinned-canary-experiment.yaml)
**Canary with requests pinned to the experiment**

Best for:
- QA testers who must always reach the experiment
- Pinning one user or session during a gradual rollout

Features:
- `traffic: split` with `spec.match`
- A header rule (`X-Experiment: checkout-v2`) and a cookie rule
  (`exp-checkout=always`) send matching requests to the experiment regardless of
  `trafficPercent`
- Rules apply only at the edge route for `spec.host`, the canary Ingress or the
  production HTTPRoute; the client, gateway or application must set the header
  or cookie

### [shared-pool-experiment.yaml](shared-pool-experiment.yaml)
**New code integrated with production pool**

Best for:
- Testing code that must coexist with existing code
- Load balancing experimental pods equally
- Features that need production traffic patterns
- Simple deployment with automatic distribution

Features:
- `traffic: all` mode
- Automatic load balancing by replica count
- No separate routing configuration
- Straightforward failure modes

### [multi-cluster-experiment.yaml](multi-cluster-experiment.yaml)
**Testing across multiple clusters**

Best for:
- Multi-region rollouts
- Gradual cluster-by-cluster deployment
- Regional feature testing
- Cluster-specific validation

Features:
- `targetClusters` specification
- Skips reconciliation on non-target clusters
- Works with GitOps (ArgoCD, Flux)
- Cluster detection via environment or ConfigMap

## Common Patterns

### Quick Start Checklist

1. **Choose Traffic Mode**
   - `none` for safe testing
   - `split` for canary rollout
   - `all` for load balancing

2. **Set TTL** (Time-To-Live)
   - `7d` for typical feature branches
   - `14d` for longer testing
   - `1d` for quick experiments
   - TTL auto-cleanup prevents resource waste

3. **Configure Replicas**
   - Start with 1-2 replicas
   - Increase with confidence
   - For `split` mode: start conservative
   - For `all` mode: match production replicas initially

4. **Add Configuration**
   - Use `config` section for feature flags
   - Override defaults in experiment ConfigMap
   - Easy tuning without redeploy

5. **Monitor and Adjust**
   - Check status: `kubectl describe experiment <name>`
   - Adjust traffic: `kubectl patch experiment <name> --type merge -p '{"spec":{"trafficPercent":15}}'`
   - Review logs: `kubectl logs -l experiment-name=<name>`

### Advanced Patterns

**Progressive Canary Rollout**
```yaml
# Day 1: 5% traffic
trafficPercent: 5
# Day 2: 10% traffic (patch and monitor)
# Day 3: 20% traffic, the default limit of a host (patch and monitor)
# Day 4: Merge the branch, or have the operator raise the limit to go further
```

**Testing Multiple Variants**
```yaml
# experiment-v1.yaml
traffic: split
host: api.example.com
trafficPercent: 5

# experiment-v2.yaml
traffic: split
host: api.example.com  # Same host, so both count against its 20% budget
trafficPercent: 10

# Production keeps 85%. An experiment on another host has a budget of its own.
```

**Cluster-Specific Rollout**
```yaml
# us-west-only.yaml
targetClusters: ["us-west-1", "us-west-2"]

# eu-central-only.yaml
targetClusters: ["eu-central-1"]

# Same branch deployed differently per cluster
```

**Long-Running Validation**
```yaml
# Run for extended period
traffic: all
baselineSelector: {app: api}  # required in all mode
replicas: 1
ttl: "30d"  # Long TTL

# Monitor performance over time
# Adjust as needed without TTL pressure
```

## Configuration Best Practices

### ConfigMap Usage
```yaml
config:
  FEATURE_FLAG: "true"
  LOG_LEVEL: debug
  CACHE_ENABLED: "false"
  TIMEOUT_MS: "5000"
```

In dynamic mode the controller writes these keys to the ConfigMap
`experiment-dyn-<name>-config` and mounts it at `/etc/config`, one file per
key, so the pod reads `/etc/config/LOG_LEVEL`. They are not environment
variables. The synced chart sets the same keys as environment variables
instead. Values are strings, so quote numbers and booleans. See
[Experiment Configuration](../../docs/config-overrides.md).

### Naming Conventions
- Use descriptive experiment names: `checkout-v2`, `payment-retry-v3`
- Match branch name pattern: `feature/checkout-v2` → `checkout-v2-experiment`
- Use lowercase with hyphens

### Resource Planning
```yaml
# Conservative (safe, good for initial testing)
replicas: 1-2
traffic: none
ttl: "7d"

# Moderate (gradual production testing)
replicas: 2-3
traffic: split
trafficPercent: 10
ttl: "14d"

# Production-like (full load testing)
replicas: match-production
traffic: all
baselineSelector: {app: api}
ttl: "21d"
```

## Troubleshooting

### Experiment stuck in Pending
```bash
# Check status and conditions
kubectl describe experiment <name>

# View controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### Canary traffic not splitting
```bash
# Verify Service exists
kubectl get svc <name>-svc

# Check why: HostBudgetExceeded means the host's traffic budget is used up
kubectl get experiment <name> \
  -o jsonpath='{.status.conditions[?(@.type=="TrafficRouted")].message}{"\n"}'

# Check Ingress is created (nginx backend; on a shared host it is expo-split-<hash>)
kubectl get ingress <name>-canary

# Verify NGINX has canary annotations
kubectl get ingress <name>-canary -o yaml
```

### Experiment stuck after TTL expiry
```bash
# Check if cleanup happened
kubectl get deployments
kubectl get configmaps

# Manual cleanup if needed
kubectl delete experiment <name>
```

## Other Files

- [dual-mode-example.yaml](dual-mode-example.yaml) and
  [dual-mode-warnings.yaml](dual-mode-warnings.yaml): Helm values files with
  synced and dynamic entries. The second one has settings that `expo lint` warns
  about.
- [valid-example.yaml](valid-example.yaml): a complete Experiment that passes
  every check.
- `invalid-*.yaml`: files that are rejected on purpose.
  [invalid-name.yaml](invalid-name.yaml) and
  [invalid-traffic.yaml](invalid-traffic.yaml) fail `expo lint`;
  [invalid-cluster.yaml](invalid-cluster.yaml) fails the admission webhook when
  the controller has a cluster list; [invalid-baseline.yaml](invalid-baseline.yaml)
  fails in the controller at reconcile time.

## Experiments Across Services

[`../tag-propagation/`](../tag-propagation/) holds a two-service group: the
experiments that share `experimentGroup: checkout-v2`, the edge and internal
HTTPRoutes for each host, and the Helm values that turn the feature on.
[`../apply/grouped.yaml`](../apply/grouped.yaml) is the same experiment as a
short `expo apply` file. The
[Tag Propagation guide](../../docs/tag-propagation.md) explains them.

## See Also

- [API Reference](../../docs/api.md) - Complete CRD specification
- [Tag Propagation](../../docs/tag-propagation.md) - Experiments across services
- [Metrics](../../docs/metrics.md) - Prometheus series for experiments
- [Troubleshooting Guide](../../docs/troubleshooting.md) - Common issues
- [Best Practices](../../docs/best-practices.md) - Design patterns
