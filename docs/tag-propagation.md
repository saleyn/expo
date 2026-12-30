# Tag propagation

Tag propagation lets a `split` experiment decide membership once, at the edge,
and carry that decision through the services that a request calls. A grouped
experiment serves the variant of every service the request reaches, not only
the service at the edge. It needs the `gateway` backend.

Use it when a change spans two services, such as a checkout flow where the
cart and payment services must both run the new version for the same users.
Without a group, each service's experiment is a separate canary, and a request
can mix versions across services.

The YAML on this page is taken from
[`examples/tag-propagation/`](https://github.com/saleyn/expo/tree/main/examples/tag-propagation),
and a test decodes those files on every run, so they stay valid.

## Prerequisites

- **A carrier that services forward, and a promotion on each hop.** The
  membership tag travels in the `baggage` header, as the entry `expo.group`.
  Each hop must also set the routing header `x-expo-group` from that entry,
  because the internal route matches the header, and Gateway API cannot read
  baggage. The application or the mesh does both: it copies `baggage` and sets
  `x-expo-group` from it on every outgoing call. Expo does not do either. A hop
  that drops the tag serves production, as described under
  [Absent tag](#absent-tag).
- **No telemetry pipeline is needed.** Baggage only has to be forwarded in the
  request path. OpenTelemetry metrics and tracing are not required.
- **The Gateway API CRDs and a Gateway implementation** that routes on request
  headers, as for any `gateway` split.

## How to use

### 1. Turn the feature on

The manager flag is off by default. With Helm, use the values file, which sets
the gateway backend and the flag:

```yaml
--8<-- "examples/tag-propagation/values.yaml"
```

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  -f examples/tag-propagation/values.yaml
```

Without the flag, admission rejects an Experiment that sets `experimentGroup`,
and a grouped experiment that reaches the reconciler is a configuration error.
The flag is a promise that the edge routes strip inbound tags. Expo checks that
promise on each route it changes, but it does not enforce it on other routes.

### 2. Mark the routes

For each host in the group, the platform owner writes two HTTPRoutes:

- an **edge** route, on the Gateway that external clients use, with a strip
  filter on every rule;
- an **internal** route, on a Gateway that only cluster traffic can reach,
  listing the same hostname.

| Annotation | Value | Meaning |
|---|---|---|
| `expo.aleynikov.org/tag-role` | `edge` | The route that external clients reach. It decides membership and sets the tag. |
| `expo.aleynikov.org/tag-role` | `internal` | The route that sibling services call. Expo adds the per-hop variant rules here. |

```yaml
--8<-- "examples/tag-propagation/edge-routes.yaml"
```

```yaml
--8<-- "examples/tag-propagation/internal-routes.yaml"
```

Apply them before the experiments. The controller does not create either route.

### 3. Create the experiments

Give every experiment in the group the same `experimentGroup`, and a `host` that
has an edge route. Each experiment keeps its own `trafficPercent`.

```yaml
--8<-- "examples/tag-propagation/experiments.yaml"
```

```bash
expo apply -f examples/tag-propagation/experiments.yaml
```

`expo apply` adds the `experiment-dyn-` prefix, so the Experiments are
`experiment-dyn-checkout-v2` and `experiment-dyn-cart-v2`. The chart renders
the same file the same way, for teams that keep experiments in Git.

### 4. Check that it is applied

```bash
# The experiment is routed by the gateway backend.
kubectl get experiment experiment-dyn-checkout-v2 -n shop \
  -o jsonpath='{.status.conditions[?(@.type=="TrafficRouted")].message}'

# The edge route carries the 90/10 split.
kubectl get httproute checkout -n shop -o jsonpath='{.spec.rules[0].backendRefs[*].weight}'

# The internal route has the tag rule, named after the experiment.
kubectl get httproute checkout-internal -n shop -o jsonpath='{.spec.rules[*].name}'
```

The second command prints `90 10`, and the third prints
`expo-experiment-dyn-checkout-v2-0`. The production rule has no name, so it
prints nothing.

Check that the group's experiments are in the metrics. The `group` label of
`expo_experiment_info` lists each experiment's group, so you can count them:

```promql
count by (group, experiment) (expo_experiment_info{group="checkout-v2"})
```

To see whether the tag reaches each service, use the propagation-coverage signal
in [Metrics](metrics.md#propagation-coverage-emitted-by-the-app-or-the-mesh).

### 5. Stop or remove the experiment

Set `enabled: false`, or delete the experiment. Expo restores the edge route and
removes the tag rules from the internal route:

```bash
expo disable experiment-dyn-checkout-v2 -n shop
# or delete it
kubectl delete experiment experiment-dyn-checkout-v2 -n shop
```

Only the rules that Expo added are removed, and the edge strip goes back on the
rules it came from (see [The edge strip](#the-edge-strip)). Other rules stay as
they are.

### 6. Add a service to the group

Add a host, its edge and internal routes, and an experiment with the same
`experimentGroup`. Nothing else changes: the new variant joins the group's
tag routing, and the other services keep theirs.

### Troubleshooting

When something is wrong, the Experiment's `TrafficRouted` condition is `False`
and its message names the problem:

| Message (abbreviated) | Fix |
|---|---|
| `HTTPRoute ... is not accepted by its parent Gateway ...` | Fix the edge route's `parentRefs` or the Gateway. Only the edge route is checked, so check the internal route's `status.parents` yourself. |
| `no HTTPRoute in namespace ... lists host ...` | Add the edge route for the host in the experiment's namespace. |
| `experimentGroup needs the manager flag --group-edge-isolation` | Set `manager.groupEdgeIsolation: true` in the chart, or remove `experimentGroup`. |
| `HTTPRoute ... needs annotation expo.aleynikov.org/tag-role: edge` | Add the annotation to the external route for the host. |
| `HTTPRoute ... rule N does not remove the inbound x-expo-group and baggage headers` | Add the strip filter to rule N of the edge route. |
| `HTTPRoute ... rule N backend M (...) has its own RequestHeaderModifier` | Move that backend's header filter to the rule, where Expo leaves it in place. |
| `experimentGroup needs an HTTPRoute annotated expo.aleynikov.org/tag-role: internal` | Add the internal route for the host. |
| `several internal HTTPRoutes list host ...` | Keep one internal route per host. |
| `several HTTPRoutes in namespace ... list host ...` | Keep one route for the host that is not internal. |

## How it works

### Membership is decided at the edge

For a request that enters through the edge route of `checkout.example.com`, the
route selects the request into the experiment with the weight, 10% in the
example. A selected request gets `x-expo-group: checkout-v2` and
`baggage: expo.group=checkout-v2`. Other requests get no tag and go to
production. A client cannot join the experiment by sending the tag itself,
because the edge strips it first.

### The tag is routed on each hop

A selected request reaches the checkout experiment. Checkout calls
`cart.example.com` on the internal Gateway, and an instrumented client forwards
the baggage. The `cart-internal` route sees the tag and sends the request to the
cart experiment. A request with no tag goes to the cart production Service.

```mermaid
flowchart LR
  client([Client]) --> edge[checkout edge route<br/>strip, then select 10%]
  edge -- selected, tagged --> cx[checkout experiment]
  edge -- not selected --> cp[checkout production]
  cx -- calls, baggage forwarded --> int[cart internal route]
  cp -- calls, no tag --> int
  int -- tagged --> ce[cart experiment]
  int -- untagged --> cprod[cart production]
```

Each Experiment decides membership at its own edge route. A request that enters
at `cart.example.com` from outside is selected there, separately from checkout.
The group only ties the variants together for requests that arrive tagged.

### The edge strip

The edge is the trust boundary. Every rule of the edge route removes the inbound
tag before anything sets it:

```yaml
    filters:
    - type: RequestHeaderModifier
      requestHeaderModifier:
        remove: [x-expo-group, baggage]
```

The controller checks for this filter on every rule. If one rule lacks it, the
grouped experiment reports a configuration error and the route is left alone.

While the experiment runs, the controller moves the strip on each rule it
weights from the rule to the production backends, and the experiment backend
sets the tag:

```yaml
  rules:
  - backendRefs:
    - name: checkout
      port: 80
      weight: 90
      filters:
      - type: RequestHeaderModifier
        requestHeaderModifier:
          remove: [x-expo-group, baggage]
    - name: experiment-dyn-checkout-v2-svc
      port: 80
      weight: 10
      filters:
      - type: RequestHeaderModifier
        requestHeaderModifier:
          set:
          - {name: x-expo-group, value: checkout-v2}
          - {name: baggage, value: expo.group=checkout-v2}
```

A strip left on the rule would undo the tag. Gateway API does not say whether
a rule's header changes run before or after a backend's, and Envoy, which Envoy
Gateway uses, applies the rule's last by default. With the remove and the set
on the backends, each request gets exactly one of them on any implementation.
The rule keeps any other header changes it makes. When the experiment is
disabled or deleted, the strip goes back on the rule, and a route whose only
header change was the strip reads back as you wrote it.

A production backend that already has its own `RequestHeaderModifier` is a
configuration error, because Gateway API allows one such filter per backend.
Move it to the rule.

Gateway API cannot remove one entry from `baggage`, so the strip removes the
whole header. Any other baggage a client sent is dropped at the edge too.

### The internal route

The controller adds one rule per production rule to the internal route. That
rule matches the promoted header `x-expo-group` with the group's value, and it
sends the request to the experiment Service. Requests without the tag match
no added rule, so they go to production. The edge route gets no tag rules. The
controller adds these rules only once a parent accepts and programs the edge route, and it
removes them again if acceptance is withdrawn.

The internal route must not be reachable from outside the cluster. If an
external client can reach it, the client can send the tag directly. Restrict
the internal Gateway to cluster traffic with network policy. Mutual TLS with an
authorization policy that allows only sibling workloads is stronger still.

### Absent tag

A hop that does not receive the tag serves production. That covers a service
that does not forward the carrier, and a queue or job that runs later without
the request context. The result is a less complete experiment, never a request
served by a variant it was not selected for.

## Limitations

- **Experiments need an edge route.** Each grouped experiment needs a route
  for its own host, marked `edge`. A service that is reached only from inside
  the cluster is not yet supported, because its split needs that route.
- **One internal route per host.** Two internal routes that list the same host
  are a configuration error.
- **Baggage is removed whole at the edge.** See [The edge strip](#the-edge-strip).
- **The platform writes the strip; the controller moves it.** Keep the strip
  in the platform's own route manifest. While an experiment runs, the edge
  route differs from that manifest, as it does for the weights; a GitOps tool
  that syncs the route should ignore `spec.rules` (see the
  [API reference](api.md#traffic-backends)). A route changed by another tool
  can drop the strip, and the next reconcile then reports a configuration
  error.
- **Expo does not run your services.** Its e2e suite runs a small test app,
  `test/images/propagator`, that copies and promotes the carrier. Your services
  must do the same. Verify with the propagation-coverage signal that they do.
