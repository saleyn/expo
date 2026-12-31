# Run a Canary

This guide takes a feature branch from an isolated experiment to a share of
real traffic, and then to promotion or rollback. It uses the branch
`feature/checkout-v2` in the namespace `production`, behind the host
`api.example.com`.

## Before you start

- The controller is installed; see [Deployment](deployment.md).
- The `expo` CLI is on your `PATH`; see [CLI Reference](cli.md).
- The host has a production route that the traffic backend can weight. On the
  default `nginx` backend that is a production Ingress for `api.example.com`; on
  the `gateway` backend it is one `HTTPRoute` that lists the host. See
  [Traffic backends](api.md#traffic-backends).
- An image for the branch exists. Without `image`, the controller runs
  `<repository>:feature-checkout-v2`; see [Image](experiment-file.md#image).

## 1. Run it with no traffic

Start isolated, so the new code runs next to production with no user traffic:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
replicas: 2
traffic: none
ttl: 7d
```

```bash
expo apply -f checkout-v2.yaml
expo list -n production
```

Wait until the phase is `Running` and the pods are ready (`2/2`). If it stays
`Pending` or turns `Failed`, `expo get experiment-dyn-checkout-v2 -n production`
shows the conditions; [Troubleshooting](troubleshooting.md) explains each one.

The TTL is a safety net: if the canary is forgotten, the controller disables it
after seven days.

## 2. Send only your own requests

Before real users reach it, route only requests that carry a header. Set
`trafficPercent: 0` with a `match` rule:

```yaml
branch: feature/checkout-v2
namespace: production
replicas: 2
traffic: split
trafficPercent: 0
host: api.example.com
match:
  header:
    name: X-Experiment
    value: checkout-v2
ttl: 7d
```

```bash
expo apply -f checkout-v2.yaml
curl -H 'X-Experiment: checkout-v2' https://api.example.com/checkout
```

Requests with the header reach the experiment, and every other request stays on
production. Check the experiment's logs to see your requests arrive:

```bash
kubectl logs -n production -l experiment-name=experiment-dyn-checkout-v2 -f
```

## 3. Open it to a small share

Give it 5% of the host's other requests. The header rule keeps working, so
testers still reach it every time:

```bash
expo set-traffic experiment-dyn-checkout-v2 -n production --mode split --percent 5
```

Each request is chosen independently, so one user can get both versions. On the
gateway backend, `splitBy: user` prevents that; see
[Keep users on one side of a split](howto-pin-users.md).

`expo set-traffic` changes the live object. If you keep the file as the source
of truth instead, set `trafficPercent: 5` and run `expo apply` again. A later
`expo apply` sets the share back to what the file says, so pick one way and
stay with it.

Check that the routing took effect:

```bash
expo list -n production
kubectl get experiment experiment-dyn-checkout-v2 -n production \
  -o jsonpath='{.status.trafficServing}{"\n"}{.status.conditions[?(@.type=="TrafficRouted")].message}{"\n"}'
```

`trafficServing` shows `5%`, and the `TrafficRouted` condition reads
`Traffic routing configured for mode: split (backend: nginx)`, or `gateway`. On
`nginx` the canary Ingress is `experiment-dyn-checkout-v2-canary`; on `gateway`
the production `HTTPRoute` now lists `experiment-dyn-checkout-v2-svc`. When other
experiments share the host on `nginx`, one canary Ingress `expo-split-<hash>`
serves them all instead.

Then wait until the experiment is ready. `Ready` is `True` when the traffic is
routed and every pod runs the current spec, so a new image that crashes keeps it
`False` with reason `PodsNotReady`, even while pods of the last image still run:

```bash
kubectl wait --for=condition=Ready experiment/experiment-dyn-checkout-v2 \
  -n production --timeout=5m
```

## 4. Watch it

Compare the experiment with production before each step up:

- Your application's own metrics, split by the pod label `experiment=true`, for
  error rate and latency.
- The experiment's logs, as in step 2.
- `expo_experiment_traffic_percent` and `expo_experiment_pods_ready`, from the
  manager; see [Monitor experiments](howto-monitoring.md).
- With `splitBy: user`, the share of requests that have no bucket. The experiment
  never gets them, so it can look clean and still fail for those clients; see
  [which traffic the experiment never gets](howto-pin-users.md#see-which-traffic-the-experiment-never-gets).

### See what the experiment served on ingress-nginx

The nginx backend splits by request, so clients without a user ID get their share
like all others. A path with little traffic can still miss the experiment: at 10%,
three requests most likely all go to production. Count, for each path, how many
requests the experiment served. The default access log of ingress-nginx names the
canary backend of each request, so nothing needs to be configured:

```bash
kubectl logs -n ingress-nginx --since=1h --tail=-1 \
  -l app.kubernetes.io/component=controller |
awk -v prod='[production-shop-80]' -v canary='-experiment-dyn-checkout-v2-svc-' '
  match($0, /\[[^] ]*\] \[[^] ]*\]/) {
    split(substr($0, RSTART, RLENGTH), backend, " ")
    if (backend[1] != prod) next
    sub(/\?.*/, "", $7)
    total[$7]++
    served[$7] += index(backend[2], canary) > 0
  }
  END {
    for (path in total)
      printf "%s\t%d\t%d\t%.0f%%\n", path, total[path], served[path],
        100 * served[path] / total[path]
  }' | sort
```

`prod` is the namespace, name and port of the production Service, as in the log.
The columns are the path, its requests, those that the experiment served, and their
share:

```
/cart	300	28	9%
/export	3	0	0%
/orders	1	1	100%
```

Here the experiment is not tested on `/export` yet: wait for more traffic, raise the
percentage, or send requests to it with `match`. If you changed `log-format-upstream`,
keep `[$proxy_upstream_name] [$proxy_alternative_upstream_name]` in it.

With the metrics of ingress-nginx enabled, Prometheus has the share of the whole host:

```promql
sum(rate(nginx_ingress_controller_requests{host="api.example.com", canary!=""}[5m]))
  / sum(rate(nginx_ingress_controller_requests{host="api.example.com"}[5m]))
```

Its `path` label is the path of the Ingress, often only `/`, so it does not show
which pages the experiment missed. When several experiments share the host, both the
log and the metric name `expo-split-<hash>`, which is all of them together.

## 5. Ramp up

Raise the share in steps, and watch between them:

```bash
expo set-traffic experiment-dyn-checkout-v2 -n production --percent 10
expo set-traffic experiment-dyn-checkout-v2 -n production --percent 20
```

20% is the default [traffic budget of a host](api.md#traffic-budget-of-a-host),
for all `split` experiments on it together. To go further, the operator of the
application first allows more on the production object. This example is for the
`nginx` backend; on `gateway`, annotate the `HTTPRoute`:

```bash
kubectl annotate ingress <production-ingress> -n production \
  expo.aleynikov.org/max-traffic-percent=50
expo set-traffic experiment-dyn-checkout-v2 -n production --percent 50
```

Without that, the 50% step does not leave the experiment at 20%: it is `Failed`
with reason `HostBudgetExceeded` and gets no traffic until you lower the share.
On `nginx` a changed annotation takes up to 30 seconds to count.

After a step that changes the image or the replicas, check `Ready` again once the
new rollout has started; until then it still describes the last one. Each step
needs enough replicas to carry its share. Raise `replicas` in the file and apply
it, or scale before the step.

## 6. Roll back

To stop sending traffic but keep the pods for debugging:

```bash
expo set-traffic experiment-dyn-checkout-v2 -n production --mode none
```

To remove the experiment's pods and routing:

```bash
expo disable experiment-dyn-checkout-v2 -n production
```

Either way the controller restores the production routing: it deletes the
canary Ingress, or puts the `HTTPRoute`'s weights back as they were. Other
experiments on the host keep their shares. The `Experiment` stays, with its
status, until you delete it.

## 7. Promote

Expo does not promote the experiment into production. When the canary looks
good, merge the branch and release production the way you normally do. Then
retire the experiment:

```bash
expo disable experiment-dyn-checkout-v2 -n production
kubectl delete experiment experiment-dyn-checkout-v2 -n production   # optional
```

To have the merge do this for you, set `disableOnMerge: true` in the file and
set up the git webhook; see [Webhook Setup](webhook-setup.md). Deleting the
branch disables the experiment too. Applying the file again does not restart it;
`expo enable <name>` does.

## Variations

- **Several experiments on one host.** Others in the namespace can use `split` on
  the same `host`, each with its own `trafficPercent`, within the host's budget.
  Production keeps the rest. On `nginx`, one of them can set `match`. See
  [Traffic budget of a host](api.md#traffic-budget-of-a-host).
- **Several services.** A canary is split at the edge, so the services it calls
  stay on production. To test a change that spans services, see
  [Share an experiment across services](tag-propagation.md).
- **Synced mode.** With Argo CD owning the experiment there is no `Experiment`
  object to change: the share comes from Git, and each step is a commit; see
  [Manage experiments with Helm and Argo CD](helm-templating-dual-mode.md).
