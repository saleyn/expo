# Let Your Own Proxy Divide the Traffic

With `router: external`, a proxy that you run decides which requests reach an
experiment. Expo still runs the experiment, limits its share and ends it. It writes no
Ingress and no `HTTPRoute` for it.

Use it when the choice needs something that a traffic backend cannot see. An example is
a custom nginx that reads the body of a POST request and hashes one of its fields. For
other cases a [traffic backend](api.md#traffic-backends) is less work:

| Goal | Use |
|---|---|
| A share of the requests | `trafficPercent` alone |
| A share of the users, by a cookie or a user ID header | [`splitBy: user`](howto-pin-users.md#split-by-user) |
| Clients that send a known header or cookie | [`match`](experiment-file.md#match-rules) |
| A share by a field of the body, or by any rule of your own | `router: external` |

## How it works

```mermaid
flowchart LR
  user[Client] --> router[Your proxy]
  router -->|the other requests| prod[Production Service]
  router -->|the share| exp[Experiment Service]
  expo[Expo] -->|writes the share| exp
  exp -.->|the proxy reads the share| router
```

There are two Services. Expo never changes the one of production. Each experiment has
one of its own, `<experiment name>-svc`, and Expo writes on it which share the
experiment may have.

## Set it up

1. Give the proxy read access to Services, and teach it
   [the rules below](#what-the-router-must-do). To try it out, start with the
   [example router](#example-openresty-that-hashes-a-field-of-the-body).

2. Apply an experiment with `router: external`:

    ```yaml
    --8<-- "examples/apply/external-router.yaml"
    ```

    ```bash
    expo apply -f external-router.yaml -n production
    ```

    `expo create` has the flag `--router external`.

3. Check what Expo published:

    ```bash
    kubectl get service experiment-dyn-checkout-v5-svc -n production \
      -o jsonpath='{.metadata.annotations}'
    ```

    ```text
    {"expo.aleynikov.org/host":"api.example.com","expo.aleynikov.org/traffic-percent":"10"}
    ```

    The share is `0` until a pod of the experiment is ready. The condition
    `TrafficRouted` then has the reason `Delegated`: the share is published, and Expo
    does not see whether the proxy applies it.

4. Change the share while the experiment runs:

    ```bash
    expo set-traffic experiment-dyn-checkout-v5 -n production --percent 15
    ```

## What Expo publishes

On the Service `<experiment name>-svc`, port 80:

| Key | Kind | Value |
|---|---|---|
| `expo.aleynikov.org/router` | label | `external` |
| `expo.aleynikov.org/host` | annotation | The `host` of the experiment |
| `expo.aleynikov.org/traffic-percent` | annotation | The share, a whole number from 0 to 100 |
| `expo.aleynikov.org/withdrawn-at` | annotation | When the share fell to 0. For Expo itself; a router ignores it |

Later releases can add keys, but do not change what these mean. If someone edits one of
them, Expo sets it back.

The share is 0 while no pod is ready, while the spec is invalid, while the experiment is
over the [budget of the host](api.md#traffic-budget-of-a-host), and from the moment that
it is disabled, expires or is deleted.

## What the router must do

- **Use a Service only with the label and a share above 0.** Match the annotation `host`
  with the host that you serve. Treat a value that is not a whole number from 0 to 100
  as 0.
- **Send everything else to production.** This includes requests without the field that
  you hash, and all requests when the Service is gone.
- **Follow changes quickly.** The time to notice a share of 0, plus your longest
  request, must be shorter than the [drain time](#when-an-experiment-ends).
- **Give the same value the same side** in every replica of the proxy. Use the same hash
  and sort the experiments, for example by name.
- **Do not send a request twice** when it reached the experiment. A POST may have had
  its effect. A connection that was never made can go to production.

## How the router finds its backends

**Production is in your own configuration.** Expo does not know which Service is
production, so the proxy names it, for example
`checkout.production.svc.cluster.local:80`.

**Experiments are found by the label.** Each one has its own Service. List them, and
compare the annotation `host`:

```bash
kubectl get services -n production -l expo.aleynikov.org/router=external \
  -o custom-columns='NAME:.metadata.name,HOST:.metadata.annotations.expo\.aleynikov\.org/host,SHARE:.metadata.annotations.expo\.aleynikov\.org/traffic-percent'
```

**The pods can be reached in two ways:**

- *Through the Service.* Send to its DNS name,
  `<experiment name>-svc.<namespace>.svc.cluster.local`, or to its cluster IP.
  Kubernetes picks a ready pod. This is the simplest way, and the example does it.
- *Directly.* Read the EndpointSlices of the Service and pick a pod yourself, for
  example to use your own load balancing. Use only the addresses that are ready:

    ```bash
    kubectl get endpointslices -n production \
      -l kubernetes.io/service-name=experiment-dyn-checkout-v5-svc \
      -o jsonpath='{range .items[*].endpoints[?(@.conditions.ready==true)]}{.addresses[0]}{"\n"}{end}'
    ```

A query for the production Service never returns pods of an experiment, and the other
way round.

**Plain nginx cannot watch the Kubernetes API.** Choose one of these:

- Lua in OpenResty that asks the API every few seconds, as in the example.
- A sidecar that watches the Services, writes the nginx configuration and reloads nginx.
- An ingress controller or gateway that you already extend with your own code, because
  it has a watch already.

**Trust only some namespaces.** Anyone who can create a Service with the label can get
traffic of the host. Read only the namespace of production, or a fixed list of
namespaces, and never the whole cluster. A `Role` in that namespace also enforces it:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: body-router
  namespace: production
rules:
- apiGroups: [""]
  resources: [services]
  verbs: [get, list, watch]
# Only when the router picks pods itself.
- apiGroups: [discovery.k8s.io]
  resources: [endpointslices]
  verbs: [get, list, watch]
```

**The Kubernetes API can be down.** Keep the last list for a time that is shorter than
the drain time, and then send everything to production. Otherwise the proxy can miss
that an experiment ended, and send requests to pods that are gone.

## Example: OpenResty that hashes a field of the body

The example reads `userId` from a JSON POST body. Every value has a fixed bucket from 0
to 99, and the experiments on the host divide the buckets by their shares. It is a
starting point, not a supported part of Expo.

Set the host, the production Service and the field in the `env` of the Deployment, then:

```bash
kubectl apply -n production -f examples/external-router/router.yaml
kubectl rollout status -n production deployment/body-router
```

Send the host's traffic to the Service `body-router`. To test it first:

```bash
kubectl port-forward -n production service/body-router 8080:80 &
curl -H 'Host: api.example.com' -H 'Content-Type: application/json' \
  -d '{"userId": "user-7"}' http://localhost:8080/
```

??? example "examples/external-router/router.yaml"

    ```yaml
    --8<-- "examples/external-router/router.yaml"
    ```

In a test with 1,000 user IDs and a share of 10%, 93 of them reached the experiment. When
the share rose to 30%, all 93 stayed there.

It asks the API every 2 seconds. When the API does not answer, it uses the last list for
up to 20 seconds.

**With several experiments on the host**, each one takes the buckets after the one before
it, in order of name. Changing the share of one can therefore move users of the ones
after it. If that matters, use a hash that includes the name of the experiment, or run
one experiment per host.

!!! warning "Reuse connections before you send much traffic"
    To stay short, the example opens a new connection to the backend for every request. A
    closed connection keeps its port for a minute, and Linux gives a pod about 28,000 of
    them for each backend. Above some 470 requests per second in one replica, requests then
    fail with 502 and nginx logs `Address not available`. Run more replicas, or keep
    connections open, for example with `balancer_by_lua` and its `enable_keepalive`.

## When an experiment ends

When the experiment is disabled, expires, is deleted, or leaves the cluster:

1. Expo publishes a share of 0 at once.
2. The pods and the Service stay for the drain time, 30 seconds by default, so that the
   proxy can stop sending requests.
3. Expo deletes them.

The same wait comes before a change of `workloadType`. An experiment that never had a
share is removed without it. If you enable the experiment again during the wait, it gets
its share back and keeps its pods.

Set the time with the manager flag `--external-router-drain`, or the chart value
`manager.externalRouterDrain`. It must be longer than your proxy takes to notice a
change, plus its longest request.

!!! warning "Foreground deletion skips the wait"
    `kubectl delete --cascade=foreground` makes Kubernetes delete the pods at once, before
    Expo can hold them. Argo CD prunes this way by default. Disable the experiment first,
    or set the sync option `PrunePropagationPolicy=background`.

Two other changes also remove pods without a wait: setting `replicas` to 0, and deleting
the pods or the workload yourself.

## Move between routers

Set or remove `router: external` on a running experiment. Its pods keep running.

- **To your proxy:** Expo removes its canary Ingress, or restores the production
  `HTTPRoute`, and then publishes the share.
- **Back to the traffic backend:** Expo removes the label and the annotations from the
  Service, and then writes the routing of the backend. Until your proxy notices, both can
  send requests to the experiment.

## Limits

- **Expo cannot check the real share.** `status.trafficServing` and the metric
  `expo_experiment_traffic_percent` show the published share. Count the requests per
  upstream in your proxy, and set an alert on it.
- **One kind of router per host.** An experiment with a share is refused with the reason
  `RouterConflict` when another one on the host uses the other kind. One with
  `trafficPercent: 0` can always join.
- **Your proxy makes the choice.** So `match`, `splitBy: user`, `selectByHeader` and
  `experimentGroup` are refused with `router: external`.
- **Dynamic mode only.** The chart and `expo lint` refuse it in synced mode.
- **The budget** is read from a production Ingress or `HTTPRoute` for the host, of the
  kind that the cluster's backend uses. A host without one has the default of the
  cluster, 20% unless the operator changed it, and at most 50%.
