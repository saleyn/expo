# Expo

![Expo - Kubernetes Experiment Controller](assets/expo-banner.jpg)

**Expo** is a Kubernetes controller that lets teams safely test risky feature
branches in production. It runs the branch as an `Experiment` resource next to
the production workload, and routes traffic to it at a level you choose. The
experiment's status, pod readiness and traffic share are visible with `kubectl`,
and it disables itself when its TTL expires.

## Traffic modes

| Mode    | What it does                                                                          | Use it for                                              |
|---------|---------------------------------------------------------------------------------------|---------------------------------------------------------|
| `none`  | Runs the experiment isolated, with no user traffic.                                   | Safe testing and integration checks in production.      |
| `split` | Sends a weighted share (`trafficPercent`) of requests to the experiment, through an ingress-nginx canary Ingress or the production Gateway API `HTTPRoute`. | Gradual rollout with a measured, adjustable exposure.   |
| `all`   | Adds the experiment's pods to the production Service pool, selected by `baselineSelector`. | Load under full production traffic, side by side. |

A `split` experiment defaults to 1% when `trafficPercent` is not set. Several can
share a host, and by default they get at most 20% of its traffic together (see
[Traffic budget of a host](api.md#traffic-budget-of-a-host)). The split
happens at the edge: the traffic backend decides which external requests go to
the experiment. Calls that those requests make to other services are not
weighted. They reach the experiment only if the callee is also serving it, or,
on the gateway backend, if the experiments share an `experimentGroup` (see
[tag propagation](tag-propagation.md)). In `all`
mode there is no weight to set: the share follows from the replica counts. With
100 production pods and one experiment replica, the experiment gets about 1% of
the traffic. See the [API reference](api.md#mode-all-shared-pool) for the details.

## Try it

Install the controller, its CRD and RBAC with one command:

```bash
kubectl apply -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

Then create an experiment. Write it in Expo's file format, which names the
branch and its traffic; Expo fills in the `apiVersion`, `kind` and name. This one
runs the `feature/checkout-v2` branch in isolation:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
traffic: none
ttl: 7d
```

```bash
expo apply -f checkout-v2.yaml
expo list -n production
```

The CLI can also create one from a branch name alone:

```bash
expo create feature/checkout-v2 --ttl 7d
```

To send the experiment 5% of the requests for a host, change the file and apply
it again:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 7d
```

Both files become the `Experiment` `experiment-dyn-checkout-v2`. `kubectl apply`
also takes that resource in full; the [API reference](api.md) lists its fields.

## Where to go next

- **[Quick start](quickstart.md)**: a first experiment, step by step.
- **How-to guides**: [run a canary](howto-canary.md),
  [switch to the Gateway API backend](howto-gateway-backend.md),
  [run experiments across several clusters](howto-multi-cluster.md),
  [monitor experiments and set up alerts](howto-monitoring.md),
  [clean up experiments when a branch merges](webhook-setup.md).
- **[Examples](examples.md)**: every example file from the repository, in full.
- **[CLI reference](cli.md)**: every `expo` command and flag.
- **[API reference](api.md)**: every field of the `Experiment` resource, and the
  [traffic backends](api.md#traffic-backends).
- **[Experiment file](experiment-file.md)**: every key of an experiment file.
- **[Deployment](deployment.md)**: install the manager and pick a traffic backend.
- **[Architecture](architecture.md)**: how the controller works.
- **[Metrics](metrics.md)**: the `expo_*` series, with example queries.
- **[Tag propagation](tag-propagation.md)**: experiments across several services.
- **[Best practices](best-practices.md)** and **[troubleshooting](troubleshooting.md)**.
- **[Dual-mode templating](helm-templating-dual-mode.md)**: synced (Helm and Argo CD)
  and dynamic (Expo) experiments from one values file.

## Source

Expo is open source under the Apache 2.0 license. The code, issues and releases
are on [GitHub](https://github.com/saleyn/expo).
