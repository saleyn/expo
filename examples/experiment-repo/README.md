# Example Experiment Repository Structure

This directory shows how to organize experiments in your team's repository using GitOps + Expo.
Experiments are written in the short experiment format: the spec keys at the top
level, with shared defaults in `config/globals.yaml`. Argo CD renders each file
with the `expo-experiments` Helm chart, and the same files work with
`expo lint` and `expo apply`. See the
[Experiment File Reference](../../docs/experiment-file.md) for every key.

## Directory Layout

```
experiment-repo/
├── README.md                             # This file
├── argocd/
│   └── applicationset.yaml               # One Argo CD Application per experiment file
├── config/
│   └── globals.yaml                      # Shared defaults for every experiment file
└── experiments/
    ├── auth/
    │   └── oauth2-integration.yaml       # Auth team: isolated, expires in 3 days
    ├── checkout/
    │   ├── README.md                     # Team notes
    │   └── payment-gateway-v2.yaml       # Checkout team: 10% canary
    └── performance/
        └── database-query-opt.yaml       # Platform team: synced, joins the production pool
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
- Easy to assign CODEOWNERS (one directory per team)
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
- Harder to assign CODEOWNERS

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

## Configuration

### Shared Defaults (config/globals.yaml)

[config/globals.yaml](config/globals.yaml) sets the defaults that every
experiment file starts from: dynamic mode, the `production` namespace, one
Deployment replica, no traffic, `disableOnMerge`, and `LOG_LEVEL: info`. It also
sets `registry` and `containerPort`, which only the chart reads.

A key in an experiment file replaces the same key from the globals. Maps such
as `config` are replaced as a whole, so an experiment that sets `config` lists
every variable it needs. `expo apply` and `expo lint` find this file by walking
up from each experiment file; Argo CD passes it to the chart before the
experiment file.

### A Team Experiment

Each file holds one experiment, and only the keys that differ from the globals:

```yaml
# experiments/checkout/payment-gateway-v2.yaml
branch: feature/payment-gateway-v2     # name: experiment-dyn-payment-gateway-v2
replicas: 2
traffic: split
trafficPercent: 10
host: api.example.com
ttl: 7d
config:
  PAYMENT_PROVIDER: stripe_v3
  LOG_LEVEL: debug
```

The name comes from the branch, so `feature/payment-gateway-v2` becomes
`experiment-dyn-payment-gateway-v2`. Set `name:` to choose another short name.
Mode comes from the globals (`dynamic`). Set `mode: synced` in a file to let Git
own that experiment instead, as `performance/database-query-opt.yaml` does.

The short format has no labels or annotations. Ownership comes from the
directory and CODEOWNERS; keep contacts in a comment at the top of the file.

### Several Experiments for One Team

A file can also hold a list under `experiments:`, with a `globals` block that
applies to that file only. Use this for a team's set of related experiments:

```yaml
globals:
  ttl: 7d
experiments:
  - name: shipping-optimizer
    branch: feature/shipping-opt
  - name: currency-converter
    branch: feature/currency-converter
```

## Deploying with Argo CD

[argocd/applicationset.yaml](argocd/applicationset.yaml) creates one Argo CD
Application per experiment file. Each Application renders the chart from the
expo repository with `config/globals.yaml` first and the experiment file second,
using Argo CD's multi-source `$values` reference.

Two details matter:

- **One file per release.** Helm replaces lists instead of merging them, so
  passing several experiment files to one release would keep only the last
  file's `experiments` list.
- **Live dial.** `expo set-traffic` and `expo disable` change `trafficPercent`
  and `enabled` on dynamic experiments. The Application ignores those two fields,
  so Argo CD does not revert them.

## Recommended Workflow

### 1. Create Feature Branch

```bash
# Create feature branch with experiment
git checkout -b feature/payment-gateway-v2

# Create experiment in experiments/checkout/
cat > experiments/checkout/payment-gateway-v2.yaml <<EOF
branch: feature/payment-gateway-v2
traffic: split
trafficPercent: 10
host: api.example.com
ttl: 7d
EOF

expo lint experiments/checkout/payment-gateway-v2.yaml
git add experiments/checkout/payment-gateway-v2.yaml
git commit -m "Add payment gateway v2 experiment"
```

### 2. Deploy with GitOps

Merge the experiment file to the branch Argo CD watches (`main` in
`argocd/applicationset.yaml`):

```bash
git push origin feature/payment-gateway-v2
# Open a pull request and merge it

# Argo CD creates the Application and syncs it
expo list -n production  # View running experiments
```

Without Argo CD, apply a dynamic experiment directly:

```bash
expo apply -f experiments/checkout/payment-gateway-v2.yaml
```

### 3. Test and Monitor

```bash
# Check status
expo get experiment-dyn-payment-gateway-v2 -n production

# Adjust traffic as needed (Argo CD ignores this field)
expo set-traffic experiment-dyn-payment-gateway-v2 --percent 25 -n production

# Monitor metrics in dashboard
# View logs: kubectl logs -n production -l experiment-name=experiment-dyn-payment-gateway-v2
```

### 4. Cleanup

```bash
# Option A: Automatic (the TTL expires, or the branch merges with disableOnMerge)
# The experiment disables itself.

# Option B: Manual
expo disable experiment-dyn-payment-gateway-v2 --force -n production

# Option C: Remove the file. Argo CD prunes the Application's objects.
git rm experiments/checkout/payment-gateway-v2.yaml
```

A synced experiment, such as `performance/database-query-opt.yaml`, has no TTL.
Remove its file to end it.

## Access Control

### Git-Based Access Control

With Argo CD applying the files, the repository decides who can change an
experiment. Use CODEOWNERS and branch protection:

**CODEOWNERS file:**
```
experiments/checkout/        @checkout-team
experiments/auth/            @auth-team
experiments/performance/     @platform-team
config/                      @platform-team
```

### Kubernetes RBAC for the Live Dial

Teams that use `expo set-traffic` or `expo disable` need `patch` on their
Experiments. RBAC `resourceNames` match exact names only, without wildcards, so
list each experiment, or give each team its own namespace and grant access to
the whole namespace:

```yaml
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: checkout-experiments-dial
  namespace: production
rules:
- apiGroups: ["expo.aleynikov.org"]
  resources: ["experiments"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["expo.aleynikov.org"]
  resources: ["experiments"]
  verbs: ["patch", "update"]
  resourceNames: ["experiment-dyn-payment-gateway-v2"]   # exact names only

---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: checkout-team-dial
  namespace: production
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: checkout-experiments-dial
subjects:
- kind: Group
  name: checkout-team@company.com
  apiGroup: rbac.authorization.k8s.io
```

## Naming Conventions

The file name does not set the experiment name; `name:` or the branch does.
Name files after the experiment so they are easy to find:

```
experiments/checkout/payment-gateway-v2.yaml   # name from feature/payment-gateway-v2
experiments/auth/oauth2-integration.yaml       # name: oauth2-integration
```

## Versioning and Retiring Experiments

Keep retired files outside `experiments/`, because the ApplicationSet deploys
every `experiments/**/*.yaml` file:

```
archive/
└── checkout/
    └── payment-v1.yaml          # Retired; not deployed
experiments/checkout/
├── payment-v2.yaml              # Current
└── payment-v2-stripe.yaml       # Variant
```

## Documentation Per Team

Each team directory can have a README, such as
[experiments/checkout/README.md](experiments/checkout/README.md). The
ApplicationSet only reads `*.yaml` files, so READMEs are not deployed.

## Automation Tips

### Pre-commit Hook

Validate experiments before commit:

```bash
#!/bin/bash
# .git/hooks/pre-commit

files=$(git diff --cached --name-only --diff-filter=ACM -- 'experiments/*.yaml')
[ -z "$files" ] || expo lint $files
```

### CI Validation

Lint every file, and render each one with the chart as Argo CD will:

```yaml
# .github/workflows/validate-experiments.yaml
# Assumes the expo repository is checked out at ./expo for its chart.
- name: Lint experiments
  run: expo lint -R experiments/

- name: Render experiments with the chart
  run: |
    for f in $(find experiments -name '*.yaml'); do
      helm template check expo/charts/expo-experiments \
        -f config/globals.yaml -f "$f" > /dev/null
    done
```

## Scaling Considerations

### For 10-50 Experiments
- Team-based organization works well
- One CODEOWNERS entry per team directory
- One file per experiment

### For 50-200 Experiments
- Split by team (checkout, auth, payment, etc.)
- Group a team's related experiments in one file with a `globals` block
- Use automation for validation
- Move retired files to `archive/`

### For 200+ Experiments
- Multiple repos per team, each with its own `config/globals.yaml`
- Automated deployment pipelines
- Experiment lifecycle management system

## See Also

- [Experiment File Reference](../../docs/experiment-file.md) - Every key and default
- [Best Practices](../../docs/best-practices.md) - Team workflows
- [CLI Reference](../../docs/cli.md) - expo commands
- [Examples](../experiments/README.md) - YAML patterns
