/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

# Best Practices

Proven strategies for safely using experiments in production.

## Feature Branch Naming

Use clear, consistent naming to make experiments discoverable:

**Good:**
- `feature/checkout-v2` - Feature name and version
- `bugfix/auth-token-leak` - Bug type and issue
- `perf/db-query-optimization` - Performance domain

**Avoid:**
- `my-branch` - Too vague, hard to match experiments
- `feature/x` - Abbreviated, unclear scope
- `random-test-123` - Looks temporary

### Naming Convention

Recommend team-wide convention:

```
{type}/{description}[-v{version}]

type: feature, bugfix, perf, refactor, experiment
description: lowercase with hyphens, max 20 chars
version: optional, increment for breaking changes
```

## Experiment Lifecycle

### Phase 1: Development (Dev Cluster)

```bash
# Create isolated experiment for safe testing
expo create feature/checkout-v2 --traffic none

# Test locally, run integration tests
# No impact to users - safe to fail
```

**TTL:** 1-3 days (dev is temporary)

**Traffic:** `none` (zero user traffic)

### Phase 2: Validation (Staging Cluster)

```bash
# Move experiment to staging
# Configure staging-specific resources (databases, APIs)
expo create feature/checkout-v2 --traffic none

# Run production-like workload
# Monitor errors and performance
```

**TTL:** 3-7 days (staging validation period)

**Traffic:** `none` or `split` with 100% (all staging users). For 100%, set the
[traffic budget](api.md#traffic-budget-of-a-host) of the staging host to 100.

### Phase 3: Canary (Production)

```bash
# Start with minimal traffic
expo create feature/checkout-v2 --traffic split --percent 5 --host api.example.com

# Monitor metrics:
# - Error rates
# - Latency
# - Resource usage
# - Business metrics
```

**Traffic:** `split` starting at 5-10%

**Increase progression:**
- 5% (baseline, monitor 1-2 hours)
- 20% (confidence building, 4-8 hours)
- 50% (significant exposure, 8+ hours)
- 100% (production ready, merge to main)

By default, all `split` experiments on a host get at most 20% of its traffic
together. Before the 50% step, the application's operator
[raises the budget](api.md#traffic-budget-of-a-host). An experiment that asks for
more than the budget is not capped: it gets no traffic at all.

**Abort criteria:**
- Error rate > 1% above baseline
- Latency p99 > 1.5x baseline
- CPU/Memory > 2x per-pod baseline
- Any security-related issue

### Phase 4: Merge/Cleanup

```bash
# Option A: Automatic cleanup (recommended)
# After TTL expires or branch is merged, experiment auto-disables

# Option B: Manual cleanup
expo disable experiment-dyn-checkout-v2 --force
```

## Experiment Configuration Best Practices

### Resource Sizing

**Start small:**
```yaml
replicas: 1
traffic: none  # zero user impact
```

**Validation phase:**
```yaml
replicas: 1-2
traffic: none or split(10%)
```

**Canary phase:**
```yaml
replicas: 2-3
traffic: split(5-20%)
```

**Rules:**
- Experiment replicas should NOT exceed production replicas
- Start with fewer replicas than you think you need
- Increase based on observed resource usage

### TTL Configuration

```yaml
ttl: 7d   # Safe default for feature branches
```

**Guidelines:**
- `1d` - Quick experiments, hourly monitoring
- `3d` - Standard features, daily check-ins
- `7d` - Complex features, gradual rollout
- `14d` - Long-running performance tests
- `21d` - Major refactors with extended validation

**Rule:** Set TTL at creation. Don't extend except for critical fixes.

### Configuration Management

**Use ConfigMap for environment differences:**

```yaml
config:
  LOG_LEVEL: debug           # Can be overridden per-environment
  CACHE_TTL: 300             # Feature-specific timeout
  FEATURE_FLAG: "true"       # Feature gate
  RETRY_ENABLED: "false"     # Gradual feature enablement
```

**Version flags with features:**
```yaml
config:
  CHECKOUT_VERSION: "2"      # Route traffic to v2
  CHECKOUT_v2_ENABLED: "true"
```

## Monitoring and Observability

### Critical Metrics to Monitor

**During canary rollout:**

1. **Error Rates**
   - Target: < 1% above baseline
   - Check: HTTP 5xx, exception rates
   - Alert threshold: > 2% increase

2. **Latency**
   - Target: p99 < 1.5x baseline
   - Check: request duration by endpoint
   - Alert threshold: > 500ms increase

3. **Resource Usage**
   - Target: < 2x per-pod baseline
   - Check: CPU, memory per experiment pod
   - Alert threshold: Exceeds resource limit

4. **Business Metrics**
   - Specific to feature (checkout completion, conversion, etc.)
   - Target: No degradation
   - Alert: > 5% decrease in key metric

### Log Aggregation

Tag experiment pods for easy filtering:

```bash
# View experiment logs
kubectl logs -l experiment-name=experiment-dyn-checkout-v2

# Tail in real-time
kubectl logs -l experiment-name=experiment-dyn-checkout-v2 -f

# With context (pod, container, timestamp)
kubectl logs -l experiment-name=experiment-dyn-checkout-v2 --timestamps=true
```

### Dashboards

Create dashboard covering:
- Experiment pod count and readiness
- Traffic percentage routing
- Error rate trend
- Latency percentiles
- Resource usage over time

Example Prometheus queries:

```promql
# Error rate for experiment
rate(http_requests_total{experiment="checkout-v2",status=~"5.."}[5m])

# Latency p99
histogram_quantile(0.99, rate(http_request_duration_seconds_bucket{experiment="checkout-v2"}[5m]))

# Pod resource usage
rate(container_cpu_usage_seconds_total{pod=~"experiment-.*"}[5m])
```

## Team Workflows

### Code Review Process

Before creating an experiment:

1. **Code Review**
   - Standard PR review process
   - Merge to feature branch
   - Run pre-deployment tests

2. **Experiment Creation**
   - Create in staging first
   - Run integration tests
   - Collect baseline metrics

3. **Canary Approval**
   - After staging validation
   - Get stakeholder sign-off
   - Define roll-out schedule

4. **Production Canary**
   - Follow graduated rollout
   - Monitor continuously
   - Prepare rollback plan

5. **Merge/Cleanup**
   - After 100% traffic or abort
   - Experiment auto-disables
   - Merge PR to production

### Handoff Documentation

For each experiment, document:

**Setup Phase:**
- Feature branch name
- Cluster targets
- Configuration changes
- Expected resource usage

**Testing Phase:**
- Staging test results
- Metrics baseline
- Known issues/workarounds

**Production Phase:**
- Rollout schedule
- Abort criteria
- Oncall contact
- Rollback instructions

**Cleanup Phase:**
- Deployment date to main
- Removal instructions
- Lessons learned

## Safety Patterns

### Blue-Green with Experiments

For zero-downtime releases:

```yaml
# Phase 1: Run experiment (green)
# - traffic: none (no user traffic)
# - Run for 24+ hours
# - Validate thoroughly

# Phase 2: Switch traffic
# - Switch production Service selector
# - Experiment becomes production pods
# - Old pods (blue) remain available

# Phase 3: Cleanup
# - Delete blue deployment after confidence period
# - Experiment auto-disables (merge to main)
```

### Gradual Rollout Pattern

Recommended progression:

```
Canary(5%) → Canary(20%) → Canary(50%) → Canary(100%) → Merge
   1-2h       4-8h        8h+         cleanup
```

Each stage:
- Monitor key metrics
- Gather feedback
- Abort if issues found
- Decision point to proceed

### Database Changes

For backward-incompatible migrations:

```yaml
# Phase 1: Experiment with old schema
# - Experiment runs with old database
# - New code handles both versions
# - Run for validation period

# Phase 2: Gradual migration
# - Switch to new schema during low-traffic hours
# - Experiment canary validates new schema
# - Fallback available

# Phase 3: Cleanup
# - Drop old schema after stable period
```

**Always deploy backward-compatible code first!**

### Cache Invalidation

For experiments changing cached behavior:

```yaml
config:
  CACHE_VERSION: "2"  # Different cache key prefix
  CACHE_TTL: 300      # Shorter TTL for validation
```

This ensures:
- Old code uses old cache
- New code uses new cache
- No collision or stale data
- Easy rollback (cache expires)

## Common Pitfalls

### ❌ Over-Confidence

**Problem:** Skipping staging validation, jumping to 100% traffic

**Solution:** Follow graduated rollout, even for "small" changes

### ❌ Insufficient Monitoring

**Problem:** Only checking error logs, missing subtle degradations

**Solution:** Monitor business metrics, latency, and resources continuously

### ❌ Long TTLs

**Problem:** Experiments running indefinitely, accumulating resources

**Solution:** Set short TTLs (7d default), force cleanup after deadline

### ❌ Shared Databases

**Problem:** Experiment pod and production competing for resources

**Solution:** Use separate database replicas, or shadow queries only

### ❌ Synchronous Traffic Routes

**Problem:** Experiment failure blocks production requests

**Solution:** Use `traffic: split` with a low `trafficPercent`, and raise it only while the metrics stay healthy

## Checklists

### Pre-Experiment Checklist

- [ ] Code is merged to feature branch
- [ ] Code review completed and approved
- [ ] Unit and integration tests pass
- [ ] Monitoring dashboard created
- [ ] Baseline metrics collected
- [ ] Team communication scheduled
- [ ] Rollback plan documented
- [ ] On-call notified

### Canary Checklist

- [ ] Staging validation completed
- [ ] Error rate baseline established
- [ ] Latency baseline established
- [ ] Resource usage baseline established
- [ ] Business metric baseline established
- [ ] Traffic starting at < 10%
- [ ] [Traffic budget](api.md#traffic-budget-of-a-host) of the host covers the planned steps
- [ ] Continuous monitoring active
- [ ] Team members aware and monitoring

### Abort Checklist

- [ ] Disable experiment immediately
- [ ] Check if traffic was actually serving
- [ ] Collect error logs and metrics
- [ ] Document failure reason
- [ ] File bug report or issue
- [ ] Notify team of abort
- [ ] Schedule post-mortem if critical

## Dual-Mode Experiments: Synced vs Dynamic

Expo supports two modes for managing experiments, each suited to different team workflows and infrastructure stacks.

### Mode: Synced (Git-Driven)

Use `mode: synced` when your team uses a GitOps tool (ArgoCD, Flux, Kargo) and Git is your single source of truth.

**Characteristics:**
- **Source of truth:** Git repository (declarative)
- **Resource naming:** `experiment-syn-<name>`
- **Owner:** GitOps tool
- **Traffic dial:** Static (requires Git commit to change)
- **TTL/Cleanup:** Manual (requires Git removal)

**When to use:**
- Your team uses ArgoCD, Flux, or Kargo for deployments
- All infrastructure changes must be version-controlled in Git
- You can tolerate the latency of making changes via Git commit
- Full audit trail through Git history is required

**Example:**
```yaml
globals:
  mode: synced
  registry: ghcr.io/my-org/my-app

experiments:
  - name: checkout-v2
    branch: feature/checkout-refactor
    mode: synced
    traffic: split
    trafficPercent: 10
    host: api.example.com
```

**Workflow:**
1. Commit experiment config to Git
2. GitOps tool syncs to cluster
3. Helm renders plain Kubernetes Deployment (`experiment-syn-*`)
4. Expo controller ignores (owns only `experiment-dyn-*` resources)

**Important:** TTL and dynamic traffic percent warnings in synced mode indicate incompatible fields. Use `expo lint` to validate before committing.

### Mode: Dynamic (Expo-Managed)

Use `mode: dynamic` when you need Expo to control the full experiment lifecycle with real-time traffic adjustments and automatic cleanup.

**Characteristics:**
- **Source of truth:** Kubernetes Experiment CRs (imperative/declarative)
- **Resource naming:** `experiment-dyn-<name>`
- **Owner:** Expo controller
- **Traffic dial:** Real-time (can patch without Git)
- **TTL/Cleanup:** Automatic (controller respects TTL)

**When to use:**
- You don't use a GitOps tool (or don't require Git for all changes)
- You need to adjust traffic dials in real-time
- You want automatic cleanup via TTL expiration
- You need programmatic control via Kubernetes API

**Example:**
```yaml
# experiments/checkout-v2.yaml
name: checkout-v2
branch: feature/checkout-refactor
replicas: 2
traffic: split
trafficPercent: 20
host: api.example.com
ttl: 7d            # Disables the experiment after 7 days
config:
  LOG_LEVEL: debug
```

**Workflow:**
1. `expo apply -f experiments/checkout-v2.yaml` creates the Experiment
   `experiment-dyn-checkout-v2`. The chart creates the same object for an
   entry with `mode: dynamic`.
2. The controller creates the Deployment, Service and routing for it.
3. `expo set-traffic experiment-dyn-checkout-v2 --mode split --percent 10`
   changes the share live, without a Git commit.
4. When the TTL expires the controller disables the experiment.

**Advantages:** Real-time control, no Git overhead, automatic cleanup

### Hybrid Mode: Both Synced and Dynamic

You can run both modes in the same cluster, each managing different experiment types:

```yaml
# experiments/checkout.yaml - mode and registry come from config/globals.yaml
globals:
  mode: synced
  registry: ghcr.io/my-org/my-app

experiments:
  # Long-running: GitOps manages it
  - name: checkout-v2
    branch: main/checkout-refactor
    mode: synced
    traffic: split
    trafficPercent: 10
    host: api.example.com

  # Quick test: Expo manages it
  - name: payment-flow-test
    branch: feature/payment-flow
    mode: dynamic
    traffic: split
    trafficPercent: 5
    host: api-test.example.com
    ttl: "24h"
```

**Use this pattern when:**
- Stable long-running experiments benefit from Git audit trail
- Quick A/B tests benefit from real-time traffic control
- Team has both GitOps tool and Expo deployment

**Naming prevents collisions:** Same branch can run in both modes with distinct prefixes (`experiment-syn-` vs `experiment-dyn-`)

### Mode Validation

Always validate your mode configuration with `expo lint`:

```bash
expo lint examples/experiments/

# Warnings for mode mismatches:
# - TTL in synced mode (ignored by Git)
# - Non-default trafficPercent in synced mode (static, requires Git)
```

Address warnings before deploying:
- **TTL in synced:** Remove TTL or switch to `mode: dynamic`
- **TrafficPercent in synced:** Keep default or switch to `mode: dynamic`

### Migration Path

#### From Synced to Dynamic

If you need real-time traffic control:

```yaml
# Before: synced, rendered by the chart from Git
- name: checkout-v2
  branch: feature/checkout-v2
  mode: synced
  traffic: split
  host: api.example.com

# After: dynamic, managed by the controller
- name: checkout-v2
  branch: feature/checkout-v2
  mode: dynamic
  traffic: split
  trafficPercent: 10
  host: api.example.com
  ttl: 7d
```

Only the dynamic entry may set `trafficPercent` and `ttl`. After the switch
the chart renders an Experiment instead of the plain Deployment, Service and
Ingress, and `expo set-traffic` changes the share live. On the next sync the GitOps tool
deletes the synced `experiment-syn-checkout-v2` objects, and the controller
creates `experiment-dyn-checkout-v2`.

#### From Dynamic to Synced

If you need Git-based control:

Create a new experiment config in `experiments/checkout-v2.yaml` with `mode: synced` and let ArgoCD/Flux sync it. Delete the old Experiment CR.

## See Also

- [CLI Reference](cli.md) - Command usage
- [API Reference](api.md) - Experiment specification
- [Helm Values Schema](helm-values-schema.md) - Dual-mode configuration
- [Helm Templating Guide](helm-templating-dual-mode.md) - Mode-based rendering patterns
- [Webhook Setup](webhook-setup.md) - Automatic cleanup
- [Deployment Guide](deployment.md) - Production setup
