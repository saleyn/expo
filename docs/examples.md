# Examples

These are the example files from the repository's `examples/` directory, shown
in full. Each one can be applied as it is, after you change the branch, image
and namespace.

The examples are experiment files, the format you write: the spec fields at the
top level, with no `apiVersion`, `kind`, or `experiment-dyn-` prefix. `expo
apply`, `expo lint` and the `expo-experiments` chart all read it, and expo fills
in the rest. Check a file, print the Experiment it makes, then apply it:

```bash
expo lint examples/apply/canary.yaml
expo apply -f examples/apply/canary.yaml --dry-run
expo apply -f examples/apply/canary.yaml
```

Under each scenario, a collapsed block shows a full `Experiment` manifest from
`examples/experiments/`. It shows the stored object, which is what
`kubectl get experiment -o yaml` prints and what plain `kubectl apply` needs.

## Explicit name and namespace

```yaml
--8<-- "examples/apply/named-and-namespaced.yaml"
```

## Shared globals and overrides

`examples/config/globals.yaml` holds defaults for the examples. `expo apply` and
`expo lint` find it automatically for files under `examples/`. Helm reads it with
`-f`. The override file sets `replicas` and `config` for its entries, and each
entry can override them again:

```yaml
--8<-- "examples/config/globals.yaml"
```

```yaml
--8<-- "examples/apply/globals-override.yaml"
```

## Several experiments in one file

A short file can list several experiments under `experiments:`, with shared
defaults in `globals:`. `expo apply` creates all of them, or none if one entry is
invalid.

```yaml
--8<-- "examples/apply/payments-sprint.yaml"
```

## Isolated experiment

`traffic: none`: the experiment runs with no user traffic. Use it to test a
feature branch in the production cluster without any risk to users.

```yaml
--8<-- "examples/apply/isolated.yaml"
```

??? example "As a full Experiment manifest (isolated-experiment.yaml)"

    ```yaml
    --8<-- "examples/experiments/isolated-experiment.yaml"
    ```

## Canary experiment

`traffic: split`: a weighted share of requests goes to the experiment through
the traffic backend, a canary Ingress or weights on the production HTTPRoute.
Move the dial live with `expo set-traffic <name> --percent <n>`. More than 20% of
a host needs a higher [traffic budget](api.md#traffic-budget-of-a-host). The
weight applies only at the edge. Services that the experiment calls, or that
call it, are not weighted (see the [API
reference](api.md#mode-split-manual-canary)).

```yaml
--8<-- "examples/apply/canary.yaml"
```

??? example "As a full Experiment manifest (canary-experiment.yaml)"

    ```yaml
    --8<-- "examples/experiments/canary-experiment.yaml"
    ```

## Pinned canary

`traffic: split` with `match`: requests with a given header value, or a cookie
set to `always`, reach the experiment whatever the weight is. Everything else
follows `trafficPercent`, so the overall share is the matched share plus
`trafficPercent` of the rest. A percentage of the matched requests is not
supported; see [the limitation and options](api.md#mode-split-manual-canary).
The rules are checked only at the edge: the canary Ingress, or the production
HTTPRoute for the host. See
[how match and trafficPercent combine](api.md#mode-split-manual-canary).

```yaml
--8<-- "examples/apply/pinned-canary.yaml"
```

??? example "As a full Experiment manifest (pinned-canary-experiment.yaml)"

    ```yaml
    --8<-- "examples/experiments/pinned-canary-experiment.yaml"
    ```

## Sticky canary

`splitBy: user`: a share of the users gets the experiment on every request, and the
others never do. It needs the gateway backend and an edge that sets a bucket for
each user. See [Keep users on one side of a split](howto-pin-users.md).

```yaml
--8<-- "examples/apply/sticky-canary.yaml"
```

## Your own router

`router: external`: a proxy that Expo does not configure sends the share, for example
by a field of the request body. Expo publishes the share on the experiment Service. See
[Let your own proxy divide the traffic](howto-external-router.md), which also has an
example of such a proxy.

```yaml
--8<-- "examples/apply/external-router.yaml"
```

## Choose an experiment by name

`selectByHeader: true`: a request with the header
`x-expo-experiment: checkout-v3` reaches the experiment. With `trafficPercent: 0`
nobody else does. It needs the gateway backend. See
[Choose an experiment by name](howto-pin-users.md#choose-an-experiment-by-name).

```yaml
--8<-- "examples/apply/select-by-header.yaml"
```

## Multi-cluster

`clusters` (the short name for `targetClusters`) limits the experiment to the
named clusters. Apply the same file to every cluster; each controller compares
the list with its own name. See
[Multi-cluster deployment](deployment.md#multi-cluster-deployment).

```yaml
--8<-- "examples/apply/multi-cluster.yaml"
```

??? example "As a full Experiment manifest (multi-cluster-experiment.yaml)"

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

The example experiment repository, `examples/experiment-repo`, keeps one short
experiment file per experiment, in a folder per team, with shared defaults in
`config/globals.yaml`. An Argo CD ApplicationSet renders each file with the
`expo-experiments` chart. See its
[README](https://github.com/saleyn/expo/blob/main/examples/experiment-repo/README.md).

The shared defaults:

```yaml
--8<-- "examples/experiment-repo/config/globals.yaml"
```

One experiment, a 10% canary whose name comes from its branch:

```yaml
--8<-- "examples/experiment-repo/experiments/checkout/payment-gateway-v2.yaml"
```

The ApplicationSet, which creates one Argo CD Application per experiment file:

```yaml
--8<-- "examples/experiment-repo/argocd/applicationset.yaml"
```

## Rejected by validation

These files are invalid. Each one is rejected at a different stage, and the
stage is listed under the file name:

- `expo lint` rejects `invalid-name.yaml` and `invalid-traffic.yaml`.
- The admission webhook rejects `invalid-cluster.yaml` when the controller has a
  cluster list. Lint cannot check cluster names, because it has no cluster list.
- The controller rejects `invalid-baseline.yaml` at reconcile time. Lint cannot
  check it, because it has no view of the production pods. The experiment
  reports `SpecValid=false` with reason `BaselineSelectorError`.

??? example "invalid-traffic.yaml (expo lint)"

    ```yaml
    --8<-- "examples/experiments/invalid-traffic.yaml"
    ```

??? example "invalid-baseline.yaml (controller, at reconcile time)"

    ```yaml
    --8<-- "examples/experiments/invalid-baseline.yaml"
    ```

??? example "invalid-name.yaml (expo lint)"

    ```yaml
    --8<-- "examples/experiments/invalid-name.yaml"
    ```

??? example "invalid-cluster.yaml (admission webhook)"

    ```yaml
    --8<-- "examples/experiments/invalid-cluster.yaml"
    ```

## Tag propagation

Two split experiments in one `experimentGroup`, with the edge and internal
routes that the gateway backend needs. The
[tag propagation guide](tag-propagation.md) explains how to use them.

### A grouped canary, from a short file

```yaml
--8<-- "examples/apply/grouped.yaml"
```

### Experiments in one group

```yaml
--8<-- "examples/tag-propagation/experiments.yaml"
```

### Helm values

```yaml
--8<-- "examples/tag-propagation/values.yaml"
```
