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
| `split` | Sends a weighted share (`trafficPercent`) of requests through a canary Ingress.       | Gradual rollout with a measured, adjustable exposure.   |
| `all`   | Adds the experiment's pods to the production Service pool, selected by `baselineSelector`. | Load under full production traffic, side by side. |

A `split` experiment defaults to 1% when `trafficPercent` is not set. The split
happens only at the edge: the canary Ingress decides which external requests go
to the experiment. Calls that those requests make to other services are not
weighted. They reach the experiment only if the callee is also serving it. In `all`
mode there is no weight to set: the share follows from the replica counts. With
100 production pods and one experiment replica, the experiment gets about 1% of
the traffic. See the [API reference](api.md#mode-all-shared-pool) for the details.

## Try it

Install the controller, its CRD and RBAC with one command:

```bash
kubectl apply -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

Then create an experiment. This one runs the `feature/checkout-v2` branch in
isolation:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
  namespace: production
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  traffic: none
  ttl: 7d
```

```bash
kubectl apply -f checkout-v2.yaml
kubectl get experiments -n production
```

The `expo` CLI does the same from a branch name and lists experiments with their
phase, traffic and expiry:

```bash
expo create feature/checkout-v2 --ttl 7d
expo list
```

To keep an experiment in a file, write the short format and apply it. Expo fills
in the `apiVersion`, `kind` and name:

```yaml
# experiment.yaml
branch: feature/checkout-v2
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 7d
```

```bash
expo apply -f experiment.yaml
```

## Where to go next

- **[Quick start](quickstart.md)**: a first experiment, step by step.
- **[Examples](examples.md)**: every example file from the repository, in full.
- **[CLI reference](cli.md)**: every `expo` command and flag.
- **[API reference](api.md)**: every field of the `Experiment` resource.
- **[Best practices](best-practices.md)** and **[troubleshooting](troubleshooting.md)**.
- **[Dual-mode templating](helm-templating-dual-mode.md)**: synced (Helm and Argo CD)
  and dynamic (Expo) experiments from one values file.

## Source

Expo is open source under the Apache 2.0 license. The code, issues and releases
are on [GitHub](https://github.com/saleyn/expo).
