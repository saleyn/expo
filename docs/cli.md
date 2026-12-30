# Expo CLI Tool (`expo`)

The `expo` command-line tool provides an easy way to manage experiments without writing YAML or using `kubectl` directly.

## Installation

Download a prebuilt binary from the latest release (no Go needed). Binaries are
published for Linux and macOS (amd64 and arm64), and for Windows (amd64 and arm64,
as `.exe` files). On Windows, see the PowerShell example in the
[README](https://github.com/saleyn/expo#install-the-expo-cli):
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

# Canary that copies the pod template of the pods labelled app=checkout
expo create feature/cache-v2 --traffic split --host cache.example.com --baseline app=checkout

# Experiment with TTL and custom namespace
expo create feature/db-opt --ttl 7d -n production

# StatefulSet experiment
expo create feature/cache-service -w StatefulSet -r 2 --baseline app=cache-service
```

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-w, --workload string` - Workload type: Deployment or StatefulSet (default: "Deployment")
- `-r, --replicas int32` - Number of pod replicas (default: 1)
- `--traffic string` - Traffic mode: none or split (default: "none")
- `--percent int32` - Traffic percentage for split mode (0-100, default: 1)
- `--split-by string` - What the percentage is a share of: `request` (default) or
  `user`, which keeps each user on one side (gateway backend; see
  [Keep users on one side of a split](howto-pin-users.md))
- `--router external` - Leave the routing to a proxy that Expo does not configure (split
  mode; see [Let your own proxy divide the traffic](howto-external-router.md))
- `--select-by-header` - Let requests choose the experiment with the header
  `x-expo-experiment` (gateway backend)
- `--host string` - Hostname for canary ingress (required for split mode)
- `--baseline key=value,...` - Labels of the production pods to copy the pod template from
- `--ttl string` - Time-to-live for auto-cleanup (e.g., "7d", "48h")
- `--enabled` - Start experiment enabled (default: true)
- `--dry-run` - Validate the experiment without creating it

**Traffic Modes:**

| Mode | Use Case | Description |
|------|----------|-------------|
| `none` | Safe testing | Zero user traffic, no production impact |
| `split` | Canary rollout | Weighted routing through the [traffic backend](api.md#traffic-backends), within the [traffic budget of the host](api.md#traffic-budget-of-a-host) |

**Branch to Experiment Name Conversion:**

```
feature/checkout-v2        → experiment-dyn-checkout-v2
bugfix/auth-token-leak     → experiment-dyn-bugfix-auth-token-leak
fix/db-connection          → experiment-dyn-fix-db-connection
```

### Apply an Experiment File

`expo apply` reads a short experiment file and creates or updates the
Experiment it describes. The file holds the spec fields at the top level. Expo
fills in `apiVersion`, `kind` and the name, so you don't write them:

```yaml
# experiment.yaml
branch: feature/checkout-v2    # name defaults to experiment-dyn-checkout-v2
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 7d
```

```bash
expo apply -f experiment.yaml              # create, or update the spec if it exists
expo apply -f experiment.yaml --dry-run    # print the full Experiment, don't apply
cat experiment.yaml | expo apply -f -      # read from stdin
```

Optional keys:
- `name` - overrides the branch-derived name. Write the short name, such as
  `checkout-v2`; expo adds the prefix for the mode.
- `namespace` - the namespace to use. Without it, `-n` applies (default
  `default`).
- `clusters` - the clusters that run the experiment, as a list. Without it, every
  cluster runs it.
- `mode` - `dynamic` (the default) or `synced`. `expo apply` creates dynamic
  experiments only; `mode: synced` entries are rendered by the Helm chart.

Shared defaults can live in `config/globals.yaml`. `expo apply` uses the nearest
one it finds by walking up from the experiment file. Pass `--globals <path>` to
use another file. The layers, lowest first, are `config/globals.yaml`, the
file's own `globals:` block, and then the entry's keys. See the
[Experiment File Reference](experiment-file.md#globals).

Keys are the Experiment spec fields, such as `workloadType`, `replicas`,
`baselineSelector` and `match`. Unknown keys are errors, so a leftover
`apiVersion:` line fails instead of being ignored.

**Several experiments in one file.** A file can hold a list under `experiments:`,
with an optional `globals:` block for the defaults every entry shares. The shape is
the same as the Helm values files that `expo lint` reads:

```yaml
globals:
  mode: dynamic
  namespace: staging
experiments:
  - name: payment-retry
    branch: feature/payment-retry
    traffic: split
    trafficPercent: 5
    host: payments.example.com
  - name: payment-idempotency
    branch: feature/payment-idempotency
```

Every entry is validated before anything is applied. One invalid entry refuses
the whole file, so no partial sprint lands. An entry's own keys override
`globals`, for any spec key, not only `mode` and `namespace`.

**One name, two prefixes.** The name is short in every file. The mode decides the
prefix: `experiment-dyn-<name>` for dynamic, `experiment-syn-<name>` for synced.
A name that already has a prefix is an error, so the same entry can switch mode
by changing one word:

```yaml
mode: dynamic    # renders experiment-dyn-checkout-v2
name: checkout-v2
```

**Using it as `kubectl expo`:** `kubectl` runs any executable named
`kubectl-<name>` on your PATH as a subcommand. Install `expo` under that name
and `kubectl expo apply -f experiment.yaml` works with the same flags:

```bash
ln -s "$(command -v expo)" "$HOME/.local/bin/kubectl-expo"
kubectl expo apply -f experiment.yaml --dry-run
```

Plain `kubectl apply` still needs the full manifest, because kubectl does not
call plugins for `apply`.

### Lint an Experiment File

`expo lint` checks experiment files and directories before they are applied or
merged. It reports errors and warnings, and exits non-zero when there is an error.

```bash
expo lint experiment.yaml                  # one file
expo lint experiments/                     # every .yaml file in a directory
expo lint -R experiments/                  # also subdirectories
expo lint --globals config/globals.yaml experiments/checkout.yaml
expo lint --traffic-backend gateway experiments/   # check against one backend
cat experiment.yaml | expo lint -          # read from stdin
```

Lint reads the same file formats as `expo apply` and the Helm chart, and full
`Experiment` resources. It rejects the same unknown keys as `expo apply`, which
the chart would ignore. A YAML document with no experiment key and no `globals`
block is not an experiment, so lint skips it. The `--globals` flag overrides the
nearest `config/globals.yaml`, as it does for `expo apply`.

`--traffic-backend nginx|gateway` names the target cluster's
[traffic backend](api.md#traffic-backends). A split field that backend cannot
honor is then an error, as admission would reject it. Without the flag, such a
field is a warning. Today those fields are `experimentGroup`, `selectByHeader` and
`splitBy: user`, which only the gateway backend honors: `--traffic-backend nginx`
rejects them, and lint without the flag warns about them. Lint does not know
whether the manager runs with
`--group-edge-isolation`, so admission can still reject a file that lint passes.
A synced entry that sets `experimentGroup` gets a warning too, because no
controller routes on the group in synced mode. `router: external`, `selectByHeader`
and `splitBy: user` are errors on a synced entry.

With `router: external`, the fields `match`, `splitBy: user`, `selectByHeader` and
`experimentGroup` are always errors, because the external router makes these choices.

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
NAME                          PHASE    ENABLED  TRAFFIC     PODS  TTL  EXPIRES                  AGE
----                          -----    -------  -------     ----  ---  -------                  ---
experiment-dyn-checkout-v2    Running  yes      none        2/2   5d   2026-12-28 09:15:00 EST  2d
experiment-dyn-payment-retry  Running  yes      split(10%)  3/3   10d  2027-01-01 17:40:00 EST  5d
experiment-dyn-auth-upgrade   Running  yes      split(5%)   1/1   3d   2026-12-26 11:02:00 EST  1d
```

`ENABLED` is `no` when `enabled` is `false`, and also when the TTL has ended or the
branch was merged or deleted.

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
expo get experiment-dyn-checkout-v2

# Get in production namespace
expo get experiment-dyn-payment-retry -n production

# Output as JSON
expo get experiment-dyn-auth-upgrade -o json
```

**Output:**

Shows full experiment status including:
- Phase (Pending, Running, Disabled, Failed)
- Pod readiness (e.g., "2/2")
- Traffic serving percentage
- Conditions (such as SpecValid, ResourcesCreated, TrafficRouted and Ready)
- Traffic backend, and on the gateway backend the route and parent Gateway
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
expo set-traffic experiment-dyn-checkout-v2 --mode split --percent 5

# Increase traffic to 15%
expo set-traffic experiment-dyn-checkout-v2 --mode split --percent 15

# Stop traffic (isolate)
expo set-traffic experiment-dyn-auth-upgrade --mode none
```

**Progressive Rollout Pattern:**

```bash
# Day 1: Initial canary
expo set-traffic experiment-dyn-feature-x --mode split --percent 5

# Monitor metrics...
# Day 2: Increase traffic
expo set-traffic experiment-dyn-feature-x --mode split --percent 20

# Monitor metrics...
# Day 3: Full rollout. Over 20%, the host's operator must raise its traffic budget first
expo set-traffic experiment-dyn-feature-x --mode split --percent 100
```

A share over the [traffic budget of the host](api.md#traffic-budget-of-a-host),
20% by default for all its `split` experiments together, is refused by the
controller and not by this command. The experiment then gets no traffic, so
check it with `expo get` after an increase.

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `--mode string` - Traffic mode: none or split (default: "split")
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
expo disable experiment-dyn-checkout-v2

# Force disable without prompt
expo disable experiment-dyn-payment-retry --force

# Disable in specific namespace
expo disable experiment-dyn-auth-upgrade -n production --force
```

**What Gets Cleaned Up:**

- ✓ Pods are terminated
- ✓ Deployment/StatefulSet is deleted
- ✓ Services and Ingresses are removed
- ✓ The ConfigMap is removed; the Experiment stays, with its `config`

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")
- `-f, --force` - Skip confirmation prompt

**Aliases:** `expo stop` and `expo cleanup` do the same. `expo list` has the alias
`ls`, and `expo enable` has `start`.

### Enable Experiment

Start an experiment again that was disabled, or that Expo stopped because its
branch was merged or deleted:

```bash
expo enable <name> [flags]
```

An experiment whose TTL has ended is refused: raise its `ttl`, which counts from
the creation, or delete it and apply it again.

`expo apply` does not restart an experiment that Expo stopped. It updates the
spec and prints a warning that says how to start it.

**Flags:**

- `-n, --namespace string` - Kubernetes namespace (default: "default")

## Common Workflows

### Safe Feature Testing

Test a risky feature branch with zero production impact:

```bash
# Create an isolated experiment that expires in 7 days
expo create feature/risky-feature --ttl 7d

# Monitor for a few days
expo list
expo get experiment-dyn-risky-feature

# If issues found, disable
expo disable experiment-dyn-risky-feature --force

# If all good, merge branch
# (The experiment disables itself when the TTL expires)
```

### Progressive Canary Rollout

Gradually roll out a new feature to production:

```bash
# 1. Create canary with minimal traffic
expo create feature/checkout-v2 --traffic split --percent 5 --host api.example.com

# 2. Monitor metrics for a few hours
expo get experiment-dyn-checkout-v2

# 3. Increase traffic
expo set-traffic experiment-dyn-checkout-v2 --percent 20

# 4. Monitor again
# 5. Full rollout. Over 20%, the host's operator must raise its traffic budget first
expo set-traffic experiment-dyn-checkout-v2 --percent 100

# 6. After verification, merge branch
```

### Multi-Day Validation

Run long-term validation on a feature:

```bash
# Create with 14-day TTL
expo create feature/auth-new --traffic split --percent 10 --host auth.example.com --ttl 14d

# Daily monitoring
expo list              # Quick status
expo get experiment-dyn-auth-new      # Detailed view

# Adjust as needed
expo set-traffic experiment-dyn-auth-new --percent 20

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

# nginx backend: verify that ingress-nginx is running
kubectl get deployment -n ingress-nginx

# gateway backend: verify that the production route is accepted
kubectl describe httproute <route> -n <namespace>

# Check error conditions
expo get <name> -o json | grep -A 5 "conditions"
```

### Cleanup not happening

```bash
# Check if experiment is disabled
expo get <name> | grep "phase"

# Force cleanup
expo disable <name> --force

# Manual resource cleanup
kubectl delete experiment <name> -n <namespace>
```

## Configuration

The CLI has no configuration file. It uses the current context of your kubeconfig,
or of the file that `KUBECONFIG` names, as `kubectl` does. The namespace is
`default` unless you pass `-n`; the namespace of the context is not used.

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
