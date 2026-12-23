# Examples

These are the example files from the repository's `examples/` directory, shown
in full. Each one can be applied as it is, after you change the branch, image
and namespace. Validate a file before applying it:

```bash
expo lint examples/experiments/canary-experiment.yaml
```

## Isolated experiment

`traffic: none`: the experiment runs with no user traffic. Use it to test a
feature branch in the production cluster without any risk to users.

```yaml
--8<-- "examples/experiments/isolated-experiment.yaml"
```

## Canary experiment

`traffic: split`: a weighted share of requests goes to the experiment through a
canary Ingress. Change `trafficPercent` on the live object to move the dial. The
weight applies only at the edge. Services that the experiment calls, or that
call it, are not weighted (see the [API
reference](api.md#mode-split-manual-canary)).

```yaml
--8<-- "examples/experiments/canary-experiment.yaml"
```

## Pinned canary

`traffic: split` with `match`: requests with a given header value, or a cookie
set to `always`, reach the experiment whatever the weight is. Everything else
follows `trafficPercent`, so the overall share is the matched share plus
`trafficPercent` of the rest. A percentage of the matched requests is not
supported; see [the limitation and options](api.md#mode-split-manual-canary). The rules are checked at the edge Ingress only; see
[how match and trafficPercent combine](api.md#mode-split-manual-canary).

```yaml
--8<-- "examples/experiments/pinned-canary-experiment.yaml"
```

## Shared pool

`traffic: all`: the experiment's pods join the production Service pool. The
`baselineSelector` names the production pods; the share comes from the replica
counts. See [how all mode works](api.md#mode-all-shared-pool).

```yaml
--8<-- "examples/experiments/shared-pool-experiment.yaml"
```

## Multi-cluster

`targetClusters` limits the experiment to the named clusters.

```yaml
--8<-- "examples/experiments/multi-cluster-experiment.yaml"
```

## Dual mode (Helm values)

A values file for a Helm chart in either mode. `mode: synced` leaves the workload
to Git and Argo CD; `mode: dynamic` makes an `Experiment` resource that Expo
manages. See the [dual-mode templating guide](helm-templating-dual-mode.md).

```yaml
--8<-- "examples/experiments/dual-mode-example.yaml"
```

## Dual mode with warnings

The same values file with settings that `expo lint` accepts but warns about.

```yaml
--8<-- "examples/experiments/dual-mode-warnings.yaml"
```

## GitOps layout

One experiment in a repository that Argo CD syncs, from the example
experiment repository.

```yaml
--8<-- "examples/experiment-repo/experiments/checkout/payment-gateway-v2.yaml"
```

## Rejected by validation

These files are meant to fail `expo lint`. They show the errors the validator
reports, so you can recognize them.

??? example "invalid-traffic.yaml"

    ```yaml
    --8<-- "examples/experiments/invalid-traffic.yaml"
    ```

??? example "invalid-baseline.yaml"

    ```yaml
    --8<-- "examples/experiments/invalid-baseline.yaml"
    ```

??? example "invalid-name.yaml"

    ```yaml
    --8<-- "examples/experiments/invalid-name.yaml"
    ```

??? example "invalid-cluster.yaml"

    ```yaml
    --8<-- "examples/experiments/invalid-cluster.yaml"
    ```
