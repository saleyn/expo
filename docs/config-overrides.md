# Configuration Overrides and Merging

How to manage configuration across experiments and production environments.

## Overview

Expo provides two ways to configure experiments:

1. **Direct Configuration** - Specify all config in the Experiment resource
2. **Override Pattern** - Merge experiment config with production config

This guide covers both patterns and when to use each.

## Direct Configuration

Simple approach: define all config directly in the Experiment spec.

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  config:
    CHECKOUT_VERSION: "2"
    PAYMENT_PROVIDER: "stripe_v3"
    LOG_LEVEL: debug
    TIMEOUT_MS: "5000"
```

**Pros:**
- Simple and self-contained
- Easy to understand what config is active
- No dependency on production config

**Cons:**
- Duplicates config already in production
- Risk of drift between experiment and production

## Override Pattern

Merge experiment config with production ConfigMap:

**1. Create base ConfigMap** (production defaults):

```bash
kubectl create configmap app-config -n production \
  --from-literal=CHECKOUT_VERSION=1 \
  --from-literal=PAYMENT_PROVIDER=stripe_v2 \
  --from-literal=LOG_LEVEL=info \
  --from-literal=TIMEOUT_MS=3000
```

**2. Create experiment with partial override**:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  config:
    CHECKOUT_VERSION: "2"
    LOG_LEVEL: debug
    # Other values inherited from production ConfigMap
```

**3. Controller merges configs** (recommended implementation):

```
Final Config = Production Config + Experiment Overrides
```

**Pros:**
- Experiment config only specifies changes
- Automatically inherits production values
- Easier maintenance (single source of truth)

**Cons:**
- Requires production ConfigMap setup
- More complex to understand
- Risk of hidden inherited values

## Recommended Approach

### For Most Experiments: Override Pattern

Use overrides when you want to test a feature variant in production:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-db-optimization
spec:
  branch: feature/db-opt
  workloadType: Deployment
  config:
    # Only override values that change
    DB_QUERY_CACHE_ENABLED: "true"
    DB_CACHE_TTL: "600"
    # Inherits: LOG_LEVEL, TIMEOUT, etc from production
```

**When to use:**
- Testing performance optimizations
- A/B testing variants
- Gradual rollouts of configuration changes

### For Risky Experiments: Direct Configuration

Use direct config when you need complete isolation:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-new-auth-provider
spec:
  branch: feature/oauth2
  workloadType: Deployment
  config:
    # Complete, isolated configuration
    AUTH_PROVIDER: oauth2
    OAUTH2_URL: https://auth.example.com
    # Everything specified explicitly
```

**When to use:**
- Testing new integrations (auth, payment)
- Major architectural changes
- When drift from production is intentional

## Configuration Hierarchy

Best practices for organizing configuration:

```
1. Base (repo defaults)
   ↓
2. Environment (dev/staging/prod)
   ↓
3. Production ConfigMap
   ↓
4. Experiment Overrides
   ↓
Final Configuration
```

### Example: Progressive Configuration

**Base defaults** (in code):
```yaml
LOG_LEVEL: info
TIMEOUT_MS: 3000
RETRY_COUNT: 3
```

**Production overrides** (ConfigMap):
```yaml
TIMEOUT_MS: 5000  # Production needs longer timeout
```

**Experiment overrides** (Experiment spec):
```yaml
config:
  LOG_LEVEL: debug  # Debug for testing
  RETRY_COUNT: 1   # Faster failure for testing
```

**Final result**:
```yaml
LOG_LEVEL: debug        # From experiment
TIMEOUT_MS: 5000        # From production ConfigMap
RETRY_COUNT: 1          # From experiment
```

## Common Patterns

### Pattern 1: Feature Flags

Enable/disable features with config:

```yaml
config:
  FEATURE_NEW_CHECKOUT: "true"
  FEATURE_ONE_CLICK_BUY: "true"
  FEATURE_SAVE_CARDS: "false"  # Disabled for this experiment
```

### Pattern 2: Canary Thresholds

Adjust thresholds for gradual rollout:

```yaml
config:
  ERROR_THRESHOLD_PERCENT: "2"  # Abort if >2% errors
  LATENCY_P99_MS: "500"        # Abort if p99 >500ms
  TIMEOUT_MS: "3000"            # Shorter timeout for fast feedback
```

### Pattern 3: Provider Selection

Test new providers/integrations:

```yaml
config:
  PAYMENT_PROVIDER: stripe_v3   # New provider
  PAYMENT_TIMEOUT_MS: "10000"   # Allow extra time for new provider
  LOG_LEVEL: debug              # Debug new provider
```

### Pattern 4: Resource Limits

Test under resource pressure:

```yaml
config:
  CACHE_MAX_SIZE_MB: "100"      # Reduced cache
  POOL_SIZE: "10"               # Smaller connection pool
  TIMEOUT_MS: "2000"            # Stricter timeout
```

## Validation Best Practices

### 1. Document All Config Keys

Create a schema or documentation file:

```yaml
# config/schema.yaml
LOG_LEVEL:
  description: "Log level (debug, info, warn, error)"
  default: "info"
  valid_values: ["debug", "info", "warn", "error"]

PAYMENT_PROVIDER:
  description: "Payment provider integration"
  default: "stripe_v2"
  valid_values: ["stripe_v2", "stripe_v3", "paypal"]
```

### 2. Validate in Experiment

Add validation to Experiment resource:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  config:
    LOG_LEVEL: debug
    PAYMENT_PROVIDER: stripe_v3
  
  # Add validation hints
  annotations:
    validate-config: "required"  # Trigger validation webhook
```

### 3. Test Configuration

Always test config before production:

```bash
# Test locally
export $(cat config/experiment-config.env | xargs)
./bin/app

# Or in staging
kubectl set env deployment/app \
  --from=configmap=experiment-config
kubectl rollout status deployment/app
```

## Migration: Production ConfigMap

To migrate existing hard-coded config:

**Step 1: Create ConfigMap**
```bash
kubectl create configmap app-config \
  --from-literal=TIMEOUT_MS=3000 \
  --from-literal=LOG_LEVEL=info \
  # ... all production settings
```

**Step 2: Update Deployment to use ConfigMap**
```yaml
spec:
  containers:
  - name: app
    envFrom:
    - configMapRef:
        name: app-config
```

**Step 3: Create experiments with overrides**
```yaml
config:
  TIMEOUT_MS: "5000"  # Override just what changed
```

## Troubleshooting

### Config not applying

```bash
# Check experiment config is valid YAML
kubectl get experiment <name> -o yaml | grep -A10 config:

# Verify ConfigMap exists
kubectl get configmap app-config -o yaml

# Check pod environment
kubectl exec pod/<name> -- env | grep CONFIG
```

### Duplicate configuration

```bash
# Remove redundant config from experiment
# Keep only values that differ from production
kubectl patch experiment <name> --type merge \
  -p '{"spec":{"config":{"UNCHANGED_KEY":null}}}'
```

### Configuration drift

```bash
# Document what's different from production
kubectl get experiment <name> -o yaml | grep -A20 config: > experiment-config.yaml
kubectl get configmap app-config -o yaml > production-config.yaml

# Compare to find drift
diff -u production-config.yaml experiment-config.yaml
```

## See Also

- [Best Practices](best-practices.md) - Configuration patterns
- [API Reference](api.md) - Config field specification
- [CLI Reference](cli.md) - Managing experiments
