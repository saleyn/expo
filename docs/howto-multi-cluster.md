# Run Experiments Across Several Clusters

Each cluster runs its own Expo controller, and each controller has a name. One
experiment file is applied to every cluster, and its `targetClusters` list says
which of them run it. The others keep the `Experiment` but create nothing for
it. This guide names the clusters, guards against typos, and rolls an
experiment out to some of them.

## 1. Install the controller in each cluster

Use the same install in every cluster; see [Deployment](deployment.md). For
example, with Helm:

```bash
for ctx in us-west-1 us-east-1 eu-central-1; do
  helm upgrade --install expo dist/chart --kube-context "$ctx" \
    --namespace expo-system --create-namespace
done
```

## 2. Name each cluster

Give each controller its name in the ConfigMap `expo-system/cluster-info`, then
restart the manager so that it reads the name:

```bash
for ctx in us-west-1 us-east-1 eu-central-1; do
  kubectl --context "$ctx" create configmap cluster-info -n expo-system \
    --from-literal=cluster-name="$ctx" --dry-run=client -o yaml \
    | kubectl --context "$ctx" apply -f -
  kubectl --context "$ctx" rollout restart deployment/expo-controller-manager -n expo-system
done
```

Here the cluster names are the kube contexts; any names work. The controller
takes its name from the `CLUSTER_NAME` environment variable, which the manifests
fill from that ConfigMap when the pod starts, and otherwise reads the ConfigMap
itself. A controller with no name is `default-cluster`.

## 3. Reject unknown names (recommended)

A typo in `targetClusters` matches no cluster, so the experiment would quietly
run nowhere. Give every controller the list of real names with
`--valid-cluster-names`:

```bash
for ctx in us-west-1 us-east-1 eu-central-1; do
  helm upgrade --install expo dist/chart --kube-context "$ctx" --namespace expo-system \
    --reuse-values \
    --set-json 'manager.args=["--leader-elect","--git-webhook-addr=:8444","--valid-cluster-names=us-west-1,us-east-1,eu-central-1"]'
done
```

`manager.args` replaces the chart's list, so keep its two defaults, as above.
With the list set, the controller marks an experiment that names another
cluster `Failed`, with `SpecValid=False` and reason `ClusterTargetingError`. With
the [admission webhook](deployment.md#admission-validation) enabled, the API
server rejects it before it is stored.

## 4. Write the experiment

List the clusters that should run it. `clusters` is the short form of
`targetClusters` in experiment files:

```yaml
# oauth2.yaml
branch: feature/oauth2-integration
namespace: production
replicas: 2
clusters:
  - us-west-1
  - us-east-1
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 21d
```

Check it before applying. Lint does not know the cluster names, which only the
controllers hold, so it checks the rest of the file:

```bash
expo lint oauth2.yaml
expo apply -f oauth2.yaml --dry-run
```

## 5. Apply it to every cluster

Apply the same file everywhere, including the clusters that should not run it.
Then a later change to `clusters` only needs the file re-applied:

```bash
for ctx in us-west-1 us-east-1 eu-central-1; do
  kubectl config use-context "$ctx"
  expo apply -f oauth2.yaml
done
```

`expo` uses the current kube context, as `kubectl` does.

## 6. Check where it runs

```bash
for ctx in us-west-1 us-east-1 eu-central-1; do
  echo "== $ctx"
  kubectl --context "$ctx" get deployment -n production experiment-dyn-oauth2-integration \
    --ignore-not-found
done
```

`us-west-1` and `us-east-1` have the Deployment; `eu-central-1` has none. The
skipping controller runs nothing for the `Experiment`, and logs
`Skipping experiment` at debug level, with the reason
`experiment does not target this cluster`.

## Roll out to more clusters

Add the cluster to `clusters` and apply the file again everywhere. The new
cluster creates the workload, and the others carry on. Removing a cluster from
the list undoes the experiment there: that cluster's controller removes its
workload, routing, Service and ConfigMap, as for a disabled experiment. If the
controller cannot read its cluster name, it retries instead of treating the
experiment as someone else's.

Each cluster weights its own copy of the experiment, so `expo set-traffic`
changes one cluster at a time. To change the share everywhere, change
`trafficPercent` in the file and apply it to every cluster.

## Synced mode

Synced entries have no `Experiment` for a controller to skip, and the
experiments chart does not render `targetClusters` for them. Choose the clusters
in the GitOps tool instead: for example, an Argo CD ApplicationSet that gives
each cluster its own values file, listing only the experiments it should run.
See [Manage experiments with Helm and Argo CD](helm-templating-dual-mode.md).
