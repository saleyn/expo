# Experiment API Documentation

## Overview

The `Experiment` custom resource allows teams to run experimental/feature branch code alongside production workloads in Kubernetes, with controlled traffic routing and automatic cleanup.

## Experiment Resource

**API Group:** `expo.aleynikov.org`  
**Version:** `v1`  
**Kind:** `Experiment`

## Spec Fields

### Required Fields

- **branch** (string): Git branch name or image tag identifier (e.g., `feature/checkout-v2`)
- **workloadType** (string): Type of workload to create: `Deployment` or `StatefulSet`

### Optional Fields

#### Deployment Configuration
- **image** (string): Container image URI. If omitted, derived from registry + branch name as `ghcr.io/org/app:branch-name`
- **replicas** (integer, default: 1): Number of pod replicas
- **config** (map): Configuration as key-value pairs, mounted to pods as ConfigMap

#### Traffic Control
- **traffic** (string, default: `none`): Traffic routing mode
  - `none`: Experiment pods isolated (no user traffic)
  - `split`: Manual canary via weighted Ingress (requires `trafficPercent` and `host`)
  - `all`: Experiment pods join production Service pool
- **trafficPercent** (integer, default: 10, range: 0-100): Percentage of traffic for split mode

#### Cluster & Environment
- **baselineSelector** (map): Label selector to identify production pods for template copying
- **targetClusters** ([]string): Clusters where experiment runs (empty = all clusters)
- **host** (string): Hostname for split mode canary Ingress

#### Lifecycle Management
- **enabled** (boolean, default: true): Whether experiment is active. Set to false to disable and cleanup
- **ttl** (string): Time-to-live (e.g., `7d`, `48h`). After TTL expires, experiment auto-disables

#### Git Webhook Integration
- **gitWebhookSecret** (string): Secret for validating git webhook signatures
- **gitProvider** (string): Git provider type (`github`, `gitlab`, `gitea`)
- **disableOnMerge** (boolean): Auto-disable when branch is merged

## Status Fields

- **phase** (string): Current lifecycle phase
  - `Pending`: Initial state, reconciliation in progress
  - `Running`: Pods are running and healthy
  - `Disabled`: Experiment disabled, resources being cleaned up
  - `Failed`: Reconciliation failed

- **podsReady** (string): Human-readable pod readiness (e.g., `2/2`)
- **trafficServing** (string): Actual traffic percentage being served (e.g., `10%`)
- **conditions** ([]Condition): Detailed status conditions
  - `Reconciling`: Reconciliation in progress
  - `ConfigValid`: ConfigMap validation passed
  - `TrafficRouted`: Traffic routing configured
- **message** (string): Human-readable error or status message
- **observedGeneration** (integer): Reflects the generation of the most recently observed Experiment

## Examples

### Minimal Experiment (no user traffic)

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: feature-checkout-v2
  namespace: production
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
```

**Result:** 1 replica of `feature-checkout-v2` branch, no user traffic, auto-cleanup in 7 days (default TTL).

### Experiment with Configuration

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: feature-payment-retry
spec:
  branch: feature/payment-retry
  workloadType: Deployment
  replicas: 2
  config:
    FEATURE_FLAG_PAYMENT_RETRY: "true"
    LOG_LEVEL: "debug"
  ttl: "24h"
```

**Result:** 2 replicas with feature flag enabled, auto-cleanup after 24 hours.

### Canary Experiment

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: feature-checkout-canary
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  replicas: 2
  traffic: split
  trafficPercent: 5
  host: api.staging.example.com
  ttl: "7d"
```

**Result:** 5% of traffic to experimental code, 95% to production. Adjust `trafficPercent` to change split live.

### StatefulSet Experiment

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: db-schema-migration
spec:
  branch: feature/db-migration
  workloadType: StatefulSet
  replicas: 2
  baselineSelector:
    app: database
```

**Result:** Stateful pods with ordinal naming (`db-schema-migration-0`, `db-schema-migration-1`), template copied from production.

### Cluster-Targeted Experiment

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: perf-test
spec:
  branch: feature/perf-optimization
  workloadType: Deployment
  targetClusters:
    - staging-eu
    - staging-us
  traffic: none
  ttl: "2h"
```

**Result:** Runs only on staging-eu and staging-us, not on production or other clusters.

## Traffic Modes in Detail

### Mode: `none` (Default)

- Experiment pods are labeled `experiment=true` and `experiment-name=<name>`
- Production Service does **not** select experiment pods
- Use for: Initial validation, logging inspection, metrics gathering
- No traffic exposure needed

### Mode: `split` (Manual Canary)

- Creates experiment Service and canary Ingress with weighted routing
- Requires `host` field (hostname for routing)
- Only one experiment can use `split` per hostname
- Requires `trafficPercent` (default 10, range 0-100)
- Adjust live by patching `trafficPercent`
- Use for: Gradual traffic exposure, manual monitoring before full rollout

```bash
# Start canary
kubectl patch experiment feature-checkout-v2 -p '{"spec":{"traffic":"split","trafficPercent":5}}'

# Increase traffic
kubectl patch experiment feature-checkout-v2 -p '{"spec":{"trafficPercent":25}}'

# Stop canary
kubectl patch experiment feature-checkout-v2 -p '{"spec":{"traffic":"none"}}'
```

### Mode: `all` (Shared Pool)

- Experiment pods added to production Service endpoint pool
- Requests load-balance across production + experiment pods
- Roughly `M/(N+M)` traffic to experiment (M=experiment replicas, N=production replicas)
- Use for: Parallel testing under full production load, side-by-side comparison
- **Warning:** Stateful workloads require identical state; use with caution

## Lifecycle

### Creation

1. User creates Experiment resource
2. Controller validates gating conditions
3. Controller creates ConfigMap (if config specified)
4. Controller creates Deployment/StatefulSet
5. Pods reconcile to ready state
6. Status updates to `Running`

### Runtime

- Pods run experimental code alongside production
- Status reflects pod readiness and traffic serving
- User can patch resource to adjust replicas, traffic, config

### Cleanup

**Automatic (TTL):**
- Experiment auto-disables after TTL expires
- All resources removed in single reconciliation

**Manual:**
- Set `enabled: false`
- Delete resource with `kubectl delete experiment <name>`
- Branch deletion via webhook (if configured)

## Best Practices

1. **Start with traffic: none** - Validate logs and metrics before exposing to users
2. **Use realistic replicas** - Mirror production replica count for accurate testing
3. **Set appropriate TTL** - Prevent forgotten experiments accumulating
4. **Use baselineSelector** - Copy production pod template for infrastructure parity
5. **Isolate writes** - Use feature flags or staging databases to prevent data corruption
6. **Document branch naming** - Use `feature/`, `bugfix/` prefixes for clarity
7. **Monitor status** - Watch `phase`, `message`, and conditions for issues

## Troubleshooting

### Experiment stuck in Pending

Check status.message:
```bash
kubectl describe experiment <name>
```

Common causes:
- Image pull failure (branch not built or not pushed)
- ConfigMap creation failed
- Permission/RBAC issues

### Traffic not routing (split mode)

- Verify `host` field matches Ingress domain
- Check only one experiment uses `split` per host
- Confirm pods pass readiness probe

### High pod restart rate

- Check ConfigMap mounting (verify volume mount syntax)
- Inspect pod logs: `kubectl logs <pod-name>`
- Review branch code for crashes

## API Compatibility

- Stable: v1
- Fully supported across Kubernetes 1.20+

