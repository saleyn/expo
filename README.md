![Expo - Kubernetes Experiment
Controller](docs/assets/expo-banner.jpg)

[![lint](https://img.shields.io/github/actions/workflow/status/saleyn/expo/lint.yaml?branch=main&label=lint)](https://github.com/saleyn/expo/actions/workflows/lint.yaml)
[![tests](https://img.shields.io/github/actions/workflow/status/saleyn/expo/tests-unit.yaml?branch=main&label=tests)](https://github.com/saleyn/expo/actions/workflows/tests-unit.yaml)
[![integration](https://img.shields.io/github/actions/workflow/status/saleyn/expo/tests-integration.yaml?branch=main&label=integration)](https://github.com/saleyn/expo/actions/workflows/tests-integration.yaml)
[![coverage](https://img.shields.io/codecov/c/github/saleyn/expo/main?label=coverage&logo=codecov)](https://codecov.io/gh/saleyn/expo)
[![release](https://img.shields.io/github/v/release/saleyn/expo)](https://github.com/saleyn/expo/releases)

**Expo** is a Kubernetes controller that enables teams to safely test risky
feature branches in production by running experimental code alongside production
workloads with controlled traffic exposure.

Teams that want to try a risky change usually have two poor options. They can
test it in staging, where it never sees real traffic or real data, or they can
ship it to production and find out what happens. Neither shows how the change
behaves under real load. Expo adds a third option: an `Experiment` resource runs
the feature branch as its own Deployment or StatefulSet next to the production
workload, and routes traffic to it at a level the team chooses, either isolated
(`none`) or a manual canary with a set share of a host's requests (`split`).
Because the experiment is a Kubernetes object, its status, pod readiness and
traffic share are visible with `kubectl`, and it is disabled or expires on its
own, through a TTL or when its branch is deleted or merged. The experiment's
exposure, lifecycle and cleanup live in one declarative object, instead of in ad
hoc commands and forgotten resources.

Expo makes the experimentation-pod pattern a native Kubernetes capability. The
article ["How to Test Risky Feature Branches in Production Without Breaking
Everything"](https://aleynikov.org/2026/12/19/experimentation-pods/) describes
the pattern.

Expo supports **dual-mode deployments**, so each experiment has a clear owner.
In **synced** mode (`mode: synced`), Git and a GitOps tool such as Argo CD own
the workload, Helm renders it as a plain Deployment, and Expo only validates it.
In **dynamic** mode (`mode: dynamic`), the experiment is an `Experiment`
resource that Expo reconciles and manages end to end. Both modes can be used
side by side from one Helm values file, with chart templates that branch on
`mode` as shown in the [Dual-Mode Guide](docs/helm-templating-dual-mode.md).
The repository ships three charts: `dist/chart` installs the controller,
`charts/expo-experiments` renders experiment files in either mode, and the optional
`charts/expo-edge-buckets` adds the Envoy Gateway filter for user pinning. You can
also copy the templates of `charts/expo-experiments` into your own chart.

## Features

- **Native Kubernetes Integration** - CRD-based declarative API with full
  controller reconciliation
- **Flexible Workloads** - Support for Deployments and StatefulSets
- **Traffic Control** - Two modes: none (isolated) and split (manual
  canary). Split runs on ingress-nginx canary Ingresses or on Gateway
  API HTTPRoutes, picked by the manager's `--traffic-backend`, and the same
  experiment file works on both
- **User Pinning** - `splitBy: user` keeps each user on one side of a split, and
  `selectByHeader` lets a tester choose an experiment by name (gateway backend).
  See [Keep users on one side of a split](docs/howto-pin-users.md)
- **Your Own Router** - With `router: external`, a proxy that Expo does not
  configure divides the traffic of a host, for example by a field of the
  request body. Expo still runs the experiment, limits its share and ends it,
  but cannot check the share that the proxy really sends. See
  [Let your own proxy divide the traffic](docs/howto-external-router.md)
- **Multi-Service Experiments** - Experiments that share an `experimentGroup`
  decide membership once at the edge and carry it through the services a
  request calls (gateway backend, opt-in)
- **Configuration** - Per-experiment ConfigMaps with production merging
- **Auto-Cleanup** - A TTL disables an experiment when it expires, and git
  webhooks from GitHub, GitLab or Gitea disable it when its branch is deleted
  or merged
- **Multi-Cluster Targeting** - One experiment file applied to every cluster
  runs only where `targetClusters` names the cluster, and the manager can
  restrict the names it accepts
- **Dual-Mode** - Synced experiments that Git and Argo CD own, and dynamic
  ones that Expo owns, from one Helm values file and chart
- **CLI** - `expo` (or `kubectl expo`) applies, lists, inspects, re-weights,
  disables and lints experiments
- **Admission Validation** - An opt-in webhook rejects invalid experiments
  before they are stored
- **Observability** - Real-time status, pod readiness, the share of traffic
  each experiment serves, and Prometheus metrics (`expo_*`) for the fleet,
  lifecycle events, Git webhooks and admission reviews

![Expo - Diagram](docs/assets/expo-diagram.jpg)

## Quick Start

### Install

Install the controller, its CRD and RBAC with one command. No checkout, Go or
Docker is needed:

```sh
kubectl apply -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

The manifest runs the `ghcr.io/saleyn/expo` image for that release in the
`expo-system` namespace. To pin a version, use the release's own file, for example
`https://github.com/saleyn/expo/releases/download/0.3.0/install.yaml`.

Wait for the controller to start:

```sh
kubectl -n expo-system rollout status deployment/expo-controller-manager
```

**Note:** Installing the CRD and cluster RBAC requires cluster-admin privileges.

### Install the expo CLI

`expo` is a standalone command-line tool. It reads your kubeconfig, so it uses the
cluster that `kubectl` uses. Download the binary for your platform from the
[latest release](https://github.com/saleyn/expo/releases/latest) and put it on your
`PATH`. Each platform also has a `kubectl-expo` build, which runs as `kubectl expo`.

- **Linux** (amd64 shown; use `expo-linux-arm64` on ARM64):
  ```sh
  curl -fsSL -o expo https://github.com/saleyn/expo/releases/latest/download/expo-linux-amd64
  chmod +x expo
  sudo mv expo /usr/local/bin/
  expo --version
  ```
  For `kubectl expo`, download `kubectl-expo-linux-amd64`, save it as
  `kubectl-expo`, and move it to `/usr/local/bin/`:
  ```sh
  curl -fsSL -o kubectl-expo https://github.com/saleyn/expo/releases/latest/download/kubectl-expo-linux-amd64
  chmod +x kubectl-expo
  sudo mv kubectl-expo /usr/local/bin/
  kubectl expo --version
  ```

- **macOS** (`darwin-arm64` for Apple Silicon, `darwin-amd64` for Intel):
  ```sh
  curl -fsSL -o expo https://github.com/saleyn/expo/releases/latest/download/expo-darwin-arm64
  chmod +x expo
  sudo mv expo /usr/local/bin/
  expo --version
  ```
  For `kubectl expo`, use `kubectl-expo-darwin-<arch>` the same way as on Linux.
  If Gatekeeper blocks a downloaded binary, run `xattr -d com.apple.quarantine
  <file>` on it.

- **Windows** (amd64 or arm64):
  ```powershell
  Invoke-WebRequest -Uri https://github.com/saleyn/expo/releases/latest/download/expo-windows-amd64.exe -OutFile expo.exe
  expo.exe --version
  ```
  Move `expo.exe` to a folder on your `PATH`. For `kubectl expo`, download
  `kubectl-expo-windows-amd64.exe` and rename it to `kubectl-expo.exe`. If
  SmartScreen warns about the unsigned binary, choose "More info" and then "Run
  anyway".

To build from source instead, see the [CLI Reference](docs/cli.md).

### Create Your First Experiment

Write the experiment in Expo's file format. It names the branch and how much
traffic the experiment gets; Expo fills in the rest. This one runs
`feature/checkout-v2` in isolation, with no user traffic, for seven days:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
replicas: 2
traffic: none
ttl: 7d
```

Apply it with the CLI:

```bash
expo apply -f checkout-v2.yaml
expo list -n production
kubectl describe experiment experiment-dyn-checkout-v2 -n production
```

The name comes from the branch: `feature/checkout-v2` becomes the `Experiment`
`experiment-dyn-checkout-v2`. To send it real traffic later, change `traffic`
and apply the file again:

```yaml
branch: feature/checkout-v2
namespace: production
replicas: 2
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 7d
```

The [Experiment File Reference](docs/experiment-file.md) lists every key, and
[`examples/apply/`](examples/apply/) has one file per traffic mode.
`kubectl apply` also takes the full `Experiment` resource, which the
[API Reference](docs/api.md) describes.

## Development

### Prerequisites
- go version v1.26.0+
- podman, or docker version 17.03+ (the Makefile uses podman when it is
  installed; set `CONTAINER_TOOL=docker` to override)
- kubectl version v1.20+
- Access to a Kubernetes v1.20+ cluster

### Build Controller
```sh
make build
```

### Build and Push the Container Image
```sh
make docker-build docker-push IMG=<some-registry>/expo:tag
```

### Deploy to Cluster

```sh
make deploy IMG=<some-registry>/expo:tag
```

**Note:** If you encounter RBAC errors, ensure you have cluster-admin
privileges.

### Uninstall

```sh
make undeploy
kubectl delete -f config/crd/bases/expo.aleynikov.org_experiments.yaml
```

For a release install, delete with the same manifest you installed:

```sh
kubectl delete -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

Deleting the CRD also deletes every `Experiment` in the cluster.

## Usage

The CLI commands take the full `Experiment` name, `experiment-dyn-<branch>`.
Each one is also a plain change to the resource, so `kubectl` works too.

### Monitor Experiment Status
```bash
expo list -n production
expo get experiment-dyn-checkout-v2 -n production      # full resource and status
kubectl describe experiment experiment-dyn-checkout-v2 -n production
kubectl logs -n production -l experiment=true -f
```

### Adjust Traffic (Canary Mode)
```bash
expo set-traffic experiment-dyn-checkout-v2 -n production --mode split --percent 10
# later
expo set-traffic experiment-dyn-checkout-v2 -n production --percent 15
```

The same with `kubectl`:
```bash
kubectl patch experiment experiment-dyn-checkout-v2 -n production --type merge \
  -p '{"spec":{"traffic":"split","trafficPercent":15}}'
```

Several experiments can share a host. Together they get at most 20% of its
traffic, unless the application's operator
[allows more](docs/api.md#traffic-budget-of-a-host).

[Run a canary](docs/howto-canary.md) covers the whole rollout, from the first
5% to promotion.

### Disable Experiment
```bash
expo disable experiment-dyn-checkout-v2 -n production
```

The controller removes the experiment's pods and routing and keeps the
`Experiment`, so its status stays readable. Setting `enabled: false` in the file
and applying it does the same. `expo enable` starts it again.

The end of the TTL and a merge or deletion of the branch stop the experiment too,
without changing its spec, so a GitOps sync does not restart it.

### Run on Several Clusters

Install the controller in each cluster with its own name, then apply the same
file everywhere. Only the clusters in `targetClusters` create the workload:

```yaml
branch: feature/checkout-v2
namespace: production
targetClusters: [us-west-1, eu-central-1]
```

See [Run experiments across several clusters](docs/howto-multi-cluster.md).

### Pick a Traffic Backend

Split mode runs on ingress-nginx (the default) or on Gateway API. Set the backend
once, for the manager; experiment files do not change:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set manager.trafficBackend=gateway   # nginx (default), gateway or auto
```

See [Traffic backends](docs/api.md#traffic-backends) for what each backend
changes in the cluster, and
[Switch to the Gateway API backend](docs/howto-gateway-backend.md) for the
steps.

An experiment can also leave the routing to a proxy of your own, with
`router: external`. See
[Let your own proxy divide the traffic](docs/howto-external-router.md).

### Share One Experiment Across Services

On the gateway backend, experiments with the same `experimentGroup` share one
membership decision: a request selected at the edge reaches the variant of
every service in the group that it calls. It is opt-in, and it needs the
manager flag and an edge and an internal route per host:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  -f examples/tag-propagation/values.yaml
kubectl apply -f examples/tag-propagation/edge-routes.yaml \
  -f examples/tag-propagation/internal-routes.yaml
expo apply -f examples/tag-propagation/experiments.yaml
```

The [Tag Propagation guide](docs/tag-propagation.md) walks through it.

### Watch the Metrics

The manager's metrics endpoint serves `expo_*` series next to the
controller-runtime ones. For example, the share of traffic each split
experiment is set to serve:

```promql
expo_experiment_traffic_percent
```

[Metrics](docs/metrics.md) lists every series, with example queries and alerts.
[Monitor experiments](docs/howto-monitoring.md) sets up scraping, a dashboard
and alerts. With several manager replicas, only the leader exports the
`expo_experiment_*` gauges.

### Lint Experiment Manifests

Validate manifests locally before they reach the cluster. `expo lint` applies the
same field constraints the CRD enforces (traffic mode, traffic percent, workload
type, required fields) plus the controller's semantic rules, so a typo is caught
instead of silently rendering nothing.

```bash
# A single file, a directory, or a glob
expo lint experiments/checkout-v2.yaml
expo lint experiments/

# Recurse into subdirectories
expo lint -R experiments/

# Read from stdin
cat experiment.yaml | expo lint -
```

`expo create --dry-run` runs the same validation on the experiment it would
create, without contacting the cluster. `create` has no mode option, so it
validates the `Experiment` CR form only; use `expo lint` for Helm-values files in
either mode.

```bash
expo create feature/checkout-v2 --traffic split --host app.example.com --dry-run
```

### Dual-Mode Experiments

Expo supports two modes for managing experiments: **synced** (Git-driven via
GitOps tools, such as ArgoCD) and **dynamic** (Expo-managed with real-time
control).

**Synced Mode** (Git owns the lifecycle):
```yaml
globals:
  mode: synced
  registry: ghcr.io/my-org/my-app

experiments:
  - name: checkout-v2
    branch: feature/checkout
    mode: synced
    traffic: split
    trafficPercent: 10
    host: api.example.com
```

Validate synced-mode experiments:
```bash
expo lint examples/experiments/dual-mode-example.yaml
# Warns (exit 0) if a synced experiment sets ttl or experimentGroup, or a
# trafficPercent other than the default 1
```

Mode is checked only in the Helm-values form (`globals.mode` and
`experiments[].mode`). Shared defaults for every experiment can live in
`config/globals.yaml`; see the [Experiment File Reference](docs/experiment-file.md).

**Dynamic Mode** (Expo owns the lifecycle) uses the same file format, with
`mode: dynamic`:
```yaml
globals:
  registry: ghcr.io/my-org/my-app

experiments:
  - name: checkout-v2
    branch: feature/checkout
    mode: dynamic
    replicas: 2
    traffic: split
    trafficPercent: 10
    host: api.example.com
    ttl: 7d          # Auto-disables after 7 days; dynamic mode only
```

Apply it with the CLI, or let the chart render it. Either way the entry becomes
the `Experiment` `experiment-dyn-checkout-v2`, whose traffic and TTL stay live:
```bash
expo lint experiments/checkout-v2.yaml
expo apply -f experiments/checkout-v2.yaml --dry-run   # print the Experiment
expo apply -f experiments/checkout-v2.yaml
expo set-traffic experiment-dyn-checkout-v2 --mode split --percent 15
```

One file can hold synced and dynamic entries side by side, as
[`examples/experiments/dual-mode-example.yaml`](examples/experiments/dual-mode-example.yaml)
does. The chart renders both. `expo apply` takes dynamic entries only: it
rejects a file with a synced entry, which belongs to the chart.

For comprehensive mode comparison and when to use each, see [Dual-Mode
Guide](docs/helm-templating-dual-mode.md) and [Best
Practices](docs/best-practices.md#dual-mode-experiments-synced-vs-dynamic).

## Documentation

**Getting Started:**
- **[Quick Start](docs/quickstart.md)** - Get running in 10 minutes
- **[Deployment Guide](docs/deployment.md)** - Production setup with HA and
  webhooks
- **[CLI Reference](docs/cli.md)** - Command-line tool usage and examples

**How-to Guides:**
- **[Run a canary](docs/howto-canary.md)** - From an isolated experiment to
  promotion or rollback
- **[Switch to the Gateway API backend](docs/howto-gateway-backend.md)** -
  Split traffic on `HTTPRoute`s instead of ingress-nginx
- **[Keep users on one side of a split](docs/howto-pin-users.md)** - Pin users by
  ID or cookie, or let a request choose an experiment by name
- **[Let your own proxy divide the traffic](docs/howto-external-router.md)** -
  Route by any rule, such as a field of the request body
- **[Run experiments across several clusters](docs/howto-multi-cluster.md)** -
  Cluster names, `targetClusters` and the allowed-names list
- **[Monitor experiments and set up alerts](docs/howto-monitoring.md)** -
  Scraping, dashboard queries and alert rules
- **[Clean up experiments when a branch merges](docs/webhook-setup.md)** - Git
  webhooks from GitHub, GitLab and Gitea
- **[Share an experiment across services](docs/tag-propagation.md)** -
  Experiment groups on the gateway backend
- **[Manage experiments with Helm and Argo CD](docs/helm-templating-dual-mode.md)** -
  Synced and dynamic experiments from one values file

**Reference & Learning:**
- **[Architecture](docs/architecture.md)** - Components, the reconcile loop and
  traffic routing
- **[API Reference](docs/api.md)** - Complete CRD specification, including the
  traffic backends
- **[Experiment File Reference](docs/experiment-file.md)** - Every key of the
  files that `expo apply`, `expo lint` and the chart read
- **[Metrics](docs/metrics.md)** - Every `expo_*` series, with example queries
- **[Best Practices](docs/best-practices.md)** - Team workflows and safety
  patterns
- **[Troubleshooting](docs/troubleshooting.md)** - Common issues and solutions
- **[Experiment Configuration](docs/config-overrides.md)** - How `config`
  reaches the pods, shared defaults, and starting from production settings
- **[Helm Values Schema](docs/helm-values-schema.md)** - Every key of the
  experiments chart's values
- **[Specifications](openspec/specs/)** - Requirements

**Examples & Testing:**
- **[Examples](docs/examples.md)** - Every example file, rendered
- **[Example Experiments](examples/experiments/README.md)** - YAML patterns
- **[Testing Guide](test/README.md)** - Run tests with k3d and podman

## Contributing

Contributions are welcome. Open an issue to discuss a change, or send a pull
request on [GitHub](https://github.com/saleyn/expo). Before sending one, run
`make lint` and `make test-unit`, and `make test-k3d` for changes to the
controller or its manifests (see the [Testing Guide](test/README.md)).

## Expo vs. Helm + Argo CD

A common question is why run a controller at all when you could keep experiment
specs in Git and let Argo CD sync them. Both work — they are different
enforcement models, and dual mode (`mode: synced` or `mode: dynamic`, set per
experiment in the same values file) lets you use each where it fits:

- **Synced mode (Helm + Argo CD) is a sync loop against Git** - the desired
  state is whatever the last commit rendered, and nothing changes it until a
  human commits. Expo validates these experiments but does not reconcile them.
- **Dynamic mode (Expo) is a control loop** - the controller watches the
  `Experiment` resources it owns and reconciles on its own schedule, so it can
  act without a Git change.

Nearly every difference below follows from that distinction.

### When dynamic mode (Expo) wins

- **Time- and event-driven enforcement** - `ttl: "7d"` auto-disables on a
  schedule the controller owns; Git has no clock. Webhooks can disable an
  experiment when its branch merges.
- **Frictionless traffic dialing** - `kubectl patch ... trafficPercent=15`
  reconciles in seconds, which is the right ergonomics for a human watching a
  manual canary. No commit/push/review/sync round trip.
- **Typed validation** - the CRD rejects an invalid `traffic` mode or an
  out-of-range `trafficPercent` at apply time. Synced-mode values are checked by
  `expo lint` before they are committed instead.
- **Real status** - `conditions`, pod readiness, and served traffic come from
  observed cluster state. Synced experiments have no Expo status; Argo CD
  reports "Synced/Healthy" against Git.

### When synced mode (Helm + Argo CD) wins

- **Audit trail** - every change to a synced experiment is a reviewable,
  revertable commit. A `kubectl patch` on a dynamic experiment is an imperative
  mutation with no durable record of who moved the dial.
- **No controller to run** - synced experiments need only Helm and Argo CD,
  which you likely already run. Dynamic experiments need Expo installed: a
  controller (cluster-admin to install) that you must monitor, upgrade, and keep
  running for TTLs and patches to reconcile.
- **Maturity and generality** - graduated, battle-tested tooling, and the chart
  renders arbitrary resources (NetworkPolicy, HPA, ServiceMonitor) that Expo's
  CRD does not model.

### Running both

Dual mode runs both models from one values file, so ownership is decided per
experiment by its `mode`. The conflict to avoid is a dynamic experiment whose
`Experiment` CR is also synced by Argo CD: a live `kubectl patch` of its
`trafficPercent` then drifts from Git, and with self-heal enabled Argo CD
reverts it on its next cycle. Keep dynamic experiments out of Argo CD's sync
scope (or exclude them from self-heal); dynamic `Experiment` CRs and every
object Expo creates for them are labeled `app.kubernetes.io/managed-by: expo`
for that purpose. Synced experiments never
create `Experiment` CRs, so this drift cannot happen to them — but their dial
changes go through Git, not `kubectl patch`.

### Rule of thumb

Use dynamic mode when experiments are short-lived, dialed by hand, and expected
to expire on their own. Use synced mode when experiments are long-lived, rarely
adjusted, and the audit trail matters. Expo complements [Argo
Rollouts](https://argoproj.github.io/argo-rollouts/) rather than replacing it —
see the [article](https://aleynikov.org/2026/12/19/experimentation-pods/)
for the full comparison.


## Related Projects

- [Argo Rollouts](https://argoproj.github.io/argo-rollouts/) - Automated canary
  deployments
- [Flagger](https://flagger.app/) - Progressive delivery platform
- [Kubebuilder](https://book.kubebuilder.io/) - Framework for building
  Kubernetes operators

## License

Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) for the
full text.
