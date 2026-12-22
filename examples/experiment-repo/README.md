# Example Experiment Repository Structure

This directory shows how to organize experiments in your team's repository using GitOps + Expo.

## Directory Layout

```
experiments/
├── README.md                          # This file
├── config/
│   └── defaults.yaml                 # Shared configuration defaults
├── auth/
│   ├── oauth2-integration.yaml       # Auth team experiments
│   └── token-refresh.yaml
├── checkout/
│   ├── payment-gateway-v2.yaml       # Checkout team experiments
│   ├── shipping-optimizer.yaml
│   └── currency-converter.yaml
└── performance/
    ├── database-query-opt.yaml       # Perf team experiments
    └── cache-invalidation.yaml
```

## Organizational Patterns

### Pattern 1: Team-Based (Recommended)

Organize by team/domain ownership:

```
experiments/
├── auth/          # Auth team owns these
├── checkout/      # Checkout team owns these
├── payments/      # Payments team owns these
└── platform/      # Platform team owns these
```

**Pros:**
- Clear ownership (git blame shows who changed what)
- Easy to apply RBAC (one directory per team)
- Self-contained experiments

**Cons:**
- Teams might have competing experiments on same feature

### Pattern 2: Feature-Based

Organize by feature or component:

```
experiments/
├── user-auth/
├── payments/
├── checkout/
└── inventory/
```

**Pros:**
- Grouped by user-facing feature
- Easy to track related experiments together

**Cons:**
- Unclear ownership (multiple teams might edit)
- Harder to RBAC

### Pattern 3: Flat

All experiments at root level:

```
experiments/
├── auth-oauth2.yaml
├── checkout-payment-v2.yaml
├── perf-db-index.yaml
└── ...
```

**Pros:**
- Simple, easy to find files
- Works for small teams (< 20 experiments)

**Cons:**
- Doesn't scale
- No clear ownership
- Hard to maintain

## Configuration Best Practices

### Shared Configuration (config/defaults.yaml)

Create defaults that all experiments inherit:

```yaml
# config/defaults.yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  namespace: production
spec:
  # Defaults for all experiments
  workloadType: Deployment
  replicas: 1
  traffic: none
  ttl: 7d
```

### Team-Specific Overrides

Each team directory overrides defaults:

```yaml
# checkout/payment-gateway-v2.yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: payment-gateway-v2
  namespace: production
  labels:
    team: checkout          # Ownership label
    feature: payments
spec:
  branch: feature/payment-gateway-v2
  workloadType: Deployment
  replicas: 2             # Override replicas
  traffic: split          # Override traffic
  trafficPercent: 10
  host: api.example.com
  ttl: 14d                # Longer TTL for important feature
  config:
    PAYMENT_PROVIDER: stripe_v2
    LOG_LEVEL: debug
```

## Recommended Workflow

### 1. Create Feature Branch

```bash
# Create feature branch with experiment
git checkout -b feature/payment-gateway-v2

# Create experiment in experiments/checkout/
mkdir -p experiments/checkout/
cat > experiments/checkout/payment-gateway-v2.yaml <<EOF
apiVersion: expo.aleynikov.org/v1
kind: Experiment
...
EOF

git add experiments/checkout/payment-gateway-v2.yaml
git commit -m "Add payment gateway v2 experiment"
```

### 2. Deploy with GitOps

Assuming ArgoCD/Flux watches experiments/:

```bash
git push origin feature/payment-gateway-v2

# GitOps deploys automatically
# Experiment appears in cluster within minutes
expo list  # View running experiments
```

### 3. Test and Monitor

```bash
# Check status
expo get payment-gateway-v2

# Adjust traffic as needed
expo set-traffic payment-gateway-v2 --percent 25

# Monitor metrics in dashboard
# View logs: kubectl logs -l experiment=payment-gateway-v2
```

### 4. Cleanup

```bash
# Option A: Automatic (branch deleted or TTL expires)
git push origin --delete feature/payment-gateway-v2
# Experiment auto-disables

# Option B: Manual
expo disable payment-gateway-v2 --force

# Experiment removed after cleanup completes
```

## RBAC and Access Control

### Setup Team Access (Kubernetes RBAC)

Restrict each team to their directory:

```yaml
---
# RBAC for checkout team
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: checkout-experiments-editor
  namespace: production
rules:
- apiGroups: ["expo.aleynikov.org"]
  resources: ["experiments"]
  verbs: ["get", "list", "create", "update", "patch", "delete"]
  resourceNames: ["payment-*", "shipping-*", "checkout-*"]  # Only their experiments

---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: checkout-team-binding
  namespace: production
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: checkout-experiments-editor
subjects:
- kind: Group
  name: checkout-team@company.com
  apiGroup: rbac.authorization.k8s.io
```

### Git-Based Access Control

Use repository branch protection:

```
experiments/checkout/
├── CODEOWNERS  # @checkout-team handles all changes
└── ...
```

**CODEOWNERS file:**
```
experiments/checkout/        @checkout-team
experiments/auth/            @auth-team
experiments/performance/     @platform-team
```

## Naming Conventions

Recommend consistent naming across teams:

```
{team}-{feature}-{version}.yaml

checkout-payment-v2.yaml
auth-oauth2-integration.yaml
perf-db-query-optimization.yaml
```

## Shared Configuration Library

For large deployments, create a shared config:

```
experiments/
├── config/
│   ├── defaults.yaml           # Base for all
│   ├── prod-defaults.yaml      # Production overrides
│   └── staging-defaults.yaml   # Staging overrides
├── auth/
│   └── ...
└── ...
```

**Using Kustomize to inherit:**

```bash
# experiments/checkout/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization

resources:
- payment-gateway-v2.yaml

commonLabels:
  team: checkout

commonAnnotations:
  owner: checkout-team@company.com
```

## Versioning Experiments

For breaking changes, version experiments:

```
experiments/checkout/
├── payment-v1.yaml            # Old (archived)
├── payment-v2.yaml            # Current
└── payment-v2-stripe.yaml     # Variant
```

## Documentation Per Team

Each team directory should have a README:

```
experiments/checkout/README.md

# Checkout Team Experiments

## Active Experiments
- payment-gateway-v2 (staging)
- shipping-optimizer (dev)

## Testing Checklist
- [ ] Unit tests pass
- [ ] Integration tests pass
- [ ] Staging validation complete
- [ ] Metrics dashboard created
- [ ] On-call notified

## Contacts
- Tech Lead: jane@company.com
- On-Call: checkout-oncall@company.com
```

## Automation Tips

### Pre-commit Hook

Validate experiments before commit:

```bash
#!/bin/bash
# .git/hooks/pre-commit

for file in $(git diff --cached --name-only experiments/); do
  if [[ $file == *.yaml ]]; then
    kubectl apply --dry-run=client -f "$file" || exit 1
  fi
done
```

### CI/CD Validation

```bash
# .github/workflows/validate-experiments.yaml
- name: Validate experiment YAML
  run: |
    for file in experiments/**/*.yaml; do
      kubectl apply --dry-run=client -f "$file"
    done
```

### Auto-Archive Old Experiments

```bash
#!/bin/bash
# Clean up experiments older than 30 days

find experiments/ -name "*.yaml" -type f -mtime +30 | while read file; do
  mkdir -p experiments/archive/
  mv "$file" "experiments/archive/$(basename $file)"
done
```

## Scaling Considerations

### For 10-50 Experiments
- Team-based organization works well
- One CODEOWNERS file per team directory
- Simple defaults.yaml

### For 50-200 Experiments
- Split by team (checkout, auth, payment, etc.)
- Create team-specific defaults
- Use automation for validation
- Archive old experiments

### For 200+ Experiments
- Multiple repos per team
- Shared Helm chart for common patterns
- Automated deployment pipelines
- Experiment lifecycle management system

## See Also

- [Best Practices](../../docs/best-practices.md) - Team workflows
- [CLI Reference](../../docs/cli.md) - expo commands
- [Examples](../experiments/README.md) - YAML patterns
