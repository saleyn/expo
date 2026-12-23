# Expo CLI Tool (`expo`)

The `expo` command-line tool provides an easy way to manage experiments without writing YAML or using `kubectl` directly.

## Installation

Download a prebuilt binary from the latest release (no Go needed). Binaries are
published for Linux and macOS (amd64 and arm64), and for Windows (amd64 and arm64,
as `.exe` files). On Windows, see the PowerShell example in the
[README](https://github.com/saleyn/expo#install-the-exp-cli):
```bash
curl -fsSL -o expo https://github.com/saleyn/expo/releases/latest/download/expo-linux-amd64
chmod +x expo
sudo mv expo /usr/local/bin/
```

The same build is also published as `kubectl-expo`. Install it under that name to
run `kubectl expo ...`:
```bash
curl -fsSL -o kubectl-expo https://github.com/saleyn/expo/releases/latest/download/kubectl-expo-linux-amd64
chmod +x kubectl-expo
sudo mv kubectl-expo /usr/local/bin/
```

To build from source (requires Go and a checkout of this repository). The binary
reports the version in the `VERSION` file:
```bash
make build-cli
sudo mv _build/expo /usr/local/bin/
```

Verify installation:
```bash
expo --version
expo --help
```

## Usage

### Create Experiment

Create a new experiment for a feature branch:

```bash
expo create <branch> [flags]
```

**Examples:**

```bash
# Basic isolated experiment (no user traffic)
expo create feature/checkout-v2

# Experiment with custom replicas
expo create feature/payment-retry -r 3

# Canary experiment with 10% traffic split
expo create feature/auth-upgrade --traffic split --percent 10 --host api.example.com

# Experiment that joins the production pool of pods labelled app=checkout
expo create feature/cache-v2 --traffic all --baseline app=checkout

# Experiment with TTL and custom namespace
expo create feature/db-opt --ttl 7d -n production

# StatefulSet experiment
expo create feature/cache-service -w StatefulSet -r 2 --traffic all
```

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-w, --workload string` - Workload type: Deployment or StatefulSet (default: "Deployment")
- `-r, --replicas int32` - Number of pod replicas (default: 1)
- `--traffic string` - Traffic mode: none, split, or all (default: "none")
- `--percent int32` - Traffic percentage for split mode (0-100, default: 1)
- `--host string` - Hostname for canary ingress (required for split mode)
- `--baseline key=value,...` - Labels of the production pods to copy the pod template from (required for all mode)
- `--ttl string` - Time-to-live for auto-cleanup (e.g., "7d", "48h")
- `--enabled` - Start experiment enabled (default: true)

**Traffic Modes:**

| Mode | Use Case | Description |
|------|----------|-------------|
| `none` | Safe testing | Zero user traffic, no production impact |
| `split` | Canary rollout | Weighted routing via NGINX Ingress |
| `all` | Shared pool | Experiment pods join the production Service pool; with N production pods and M replicas the experiment gets about M/(N+M) of the traffic (requires `--baseline`) |

**Branch to Experiment Name Conversion:**

```
feature/checkout-v2        → checkout-v2
bugfix/auth-token-leak     → auth-token-leak
fix/db-connection          → db-connection
```

### List Experiments

Show all experiments in a namespace:

```bash
expo list [flags]
```

**Examples:**

```bash
# List in default namespace
expo list

# List in production namespace
expo list -n production

# Show expiration times in UTC
expo list --utc

# Oldest-expiring first, then by name
expo list --sort expires,name

# Phase in reverse order, then by TTL
expo list -s phase:desc,ttl

# Output as JSON
expo list -o json
```

**Output Format:**

```
NAME           PHASE    ENABLED  TRAFFIC      PODS  TTL   EXPIRES                 AGE
----           -----    -------  -------      ----  ---   -------                 ---
checkout-v2    Running  yes      none         2/2   5d    2026-12-28 09:15:00 EST  2d
payment-retry  Running  yes      split(10%)   3/3   10d   2027-01-01 17:40:00 EST  5d
auth-upgrade   Running  yes      all          1/1   3d    2026-12-26 11:02:00 EST  1d
```

`EXPIRES` is the creation time plus `ttl`, in local time with its zone
abbreviation. With `--utc`, it is shown in UTC. Experiments without a `ttl`
show `-`.

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-o, --output string` - Output format: table or json (default: "table")
- `--utc` - Show expiration times in UTC instead of local time
- `-s, --sort string` - Sort by comma-separated columns, each optionally `:asc` or `:desc` (see below)

**Sorting:** columns are `name`, `phase`, `enabled`, `traffic`, `pods`, `ttl`,
`expires` and `age`, matching the table headers (case-insensitive). Columns are
compared in the order given, and name, ascending, breaks any remaining tie.
Without `--sort`, rows are sorted by name.

- `:asc` is the default; `:desc` reverses that column only.
- `pods` compares ready pods, then total pods, as numbers.
- `age` ascending shows the youngest first; `ttl` ascending shortest first;
  `expires` ascending soonest first.
- An experiment with no value for the column (for example no TTL) sorts last,
  whatever the direction.
- `--sort` applies to `-o json` output too.

### Get Experiment

Display detailed information about an experiment:

```bash
expo get <name> [flags]
```

**Examples:**

```bash
# Get experiment status
expo get checkout-v2

# Get in production namespace
expo get payment-retry -n production

# Output as JSON
expo get auth-upgrade -o json
```

**Output:**

Shows full experiment status including:
- Phase (Pending, Running, Disabled, Failed)
- Pod readiness (e.g., "2/2")
- Traffic serving percentage
- Conditions (Reconciling, ConfigValid, TrafficRouted)
- Last message

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-o, --output string` - Output format: yaml or json (default: "yaml")

### Set Traffic

Adjust traffic routing for an experiment:

```bash
expo set-traffic <name> [flags]
```

**Examples:**

```bash
# Start canary with 5% traffic
expo set-traffic checkout-v2 --mode split --percent 5

# Increase traffic to 25%
expo set-traffic checkout-v2 --mode split --percent 25

# Switch to production pool
expo set-traffic payment-retry --mode all

# Stop traffic (isolate)
expo set-traffic auth-upgrade --mode none
```

**Progressive Rollout Pattern:**

```bash
# Day 1: Initial canary
expo set-traffic feature-x --mode split --percent 5

# Monitor metrics...
# Day 2: Increase traffic
expo set-traffic feature-x --mode split --percent 25

# Monitor metrics...
# Day 3: Full rollout
expo set-traffic feature-x --mode split --percent 100

# Or switch to shared pool
expo set-traffic feature-x --mode all
```

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `--mode string` - Traffic mode: none, split, or all (default: "split")
- `--percent int32` - Traffic percentage for split mode (0-100). Without it, an
  experiment already in split mode keeps its weight, and one switching into split
  mode starts at 1%

### Disable Experiment

Stop and clean up an experiment:

```bash
expo disable <name> [flags]
```

**Examples:**

```bash
# Disable with confirmation prompt
expo disable checkout-v2

# Force disable without prompt
expo disable payment-retry --force

# Disable in specific namespace
expo disable auth-upgrade -n production --force
```

**What Gets Cleaned Up:**

- ✓ Pods are terminated
- ✓ Deployment/StatefulSet is deleted
- ✓ Services and Ingresses are removed
- ✓ ConfigMaps are preserved for auditing

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-f, --force` - Skip confirmation prompt
- `--aliases` - Shorter commands: `stop`, `cleanup`

## Common Workflows

### Safe Feature Testing

Test a risky feature branch with zero production impact:

```bash
# Create isolated experiment
expo create feature/risky-feature

# Monitor for a few days
expo list
expo get feature-risky-feature

# If issues found, disable
expo disable feature-risky-feature --force

# If all good, merge branch
# (Experiment auto-disables after TTL)
```

### Progressive Canary Rollout

Gradually roll out a new feature to production:

```bash
# 1. Create canary with minimal traffic
expo create feature/checkout-v2 --traffic split --percent 5 --host api.example.com

# 2. Monitor metrics for a few hours
expo get checkout-v2

# 3. Increase traffic
expo set-traffic checkout-v2 --percent 25

# 4. Monitor again
# 5. Full rollout
expo set-traffic checkout-v2 --percent 100

# 6. After verification, merge branch
```

### Shared Load Testing

Test new code handling production traffic patterns:

```bash
# 1. Start with 1 replica in shared pool
expo create feature/db-opt -r 1 --traffic all

# 2. Monitor performance and errors
expo get db-opt

# 3. If stable, increase replicas
kubectl patch experiment db-opt --type merge -p '{"spec":{"replicas":3}}'

# 4. After verification, merge
```

### Multi-Day Validation

Run long-term validation on a feature:

```bash
# Create with 14-day TTL
expo create feature/auth-new --traffic split --percent 10 --ttl 14d

# Daily monitoring
expo list              # Quick status
expo get auth-new      # Detailed view

# Adjust as needed
expo set-traffic auth-new --percent 20

# After 14 days, auto-cleanup occurs
```

## Troubleshooting

### Experiment not creating

```bash
# Check cluster access
kubectl get experiments

# Check namespace exists
kubectl get namespace <namespace>

# Check controller is running
kubectl get deployment -n expo-system
```

### Traffic not updating

```bash
# Check experiment status
expo get <name>

# Verify NGINX Ingress is running
kubectl get deployment -n ingress-nginx

# Check error conditions
expo get <name> -o json | grep -A 5 "conditions"
```

### Cleanup not happening

```bash
# Check if experiment is disabled
expo get <name> | grep "enabled"

# Force cleanup
expo disable <name> --force

# Manual resource cleanup
kubectl delete experiment <name> -n <namespace>
```

## Configuration

### Setting Default Namespace

Create `~/.config/exp/config.yaml`:

```yaml
namespace: production
```

Then commands use `production` as default:

```bash
expo list              # Lists in production namespace
expo get checkout-v2   # Gets from production namespace
```

### Setting Default Output Format

Add to config:

```yaml
namespace: production
output: json          # Default to JSON output
```

## Tips & Best Practices

1. **Start conservative**: Create experiments with `--traffic none` first
2. **Monitor before scaling**: Check metrics before increasing traffic
3. **Use TTL**: Always set `--ttl` to auto-cleanup after testing
4. **Name clearly**: Use descriptive experiment names matching branch names
5. **Document changes**: Keep notes on what each experiment tests
6. **Verify cleanup**: Check resources are removed after disabling
7. **Test rollback**: Verify you can disable an experiment cleanly

## See Also

- [API Reference](api.md) - CRD specification
- [Examples](https://github.com/saleyn/expo/blob/main/examples/experiments/README.md) - YAML examples
- [Best Practices](best-practices.md) - Design patterns
- [Troubleshooting](troubleshooting.md) - Common issues
