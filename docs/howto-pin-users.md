# Keep Users on One Side of a Split

A plain split chooses a side for each request, so one user can get both versions,
and a retry can reach the other one. This page shows the ways to pin a user, a
tester or a client to one side, and how to set each one up.

Two of them, `splitBy: user` and `selectByHeader`, need the
[gateway backend](howto-gateway-backend.md) and an experiment in dynamic mode.

## Which one to use

| Goal | Use | Backend |
|---|---|---|
| See whether the new version fails or is slow, when it does not matter who gets it | `trafficPercent` alone | both |
| Give a share of the users the new version, each of them always the same one | `trafficPercent` with `splitBy: user` | gateway |
| Let testers open any experiment by its name, or production | `selectByHeader: true` | gateway |
| Pin a known client, a customer or an office by a header it sends already | `match` | both |
| Test with nobody else on the experiment | `trafficPercent: 0` with `match` or `selectByHeader` | see above |

What each user sees while an experiment has `trafficPercent: 10`:

| User | `splitBy: request` | `splitBy: user` |
|---|---|---|
| Ann, whose bucket belongs to the experiment | Each request has a 10% chance of the experiment | Every request reaches the experiment |
| Ben, whose bucket does not | The same 10% chance | Every request reaches production |
| A script that sends no cookie and no user ID | The same 10% chance | Every request reaches production |
| Dana, who sends `x-expo-experiment: production` | Production, if an experiment on the host sets `selectByHeader` | The same |

Where a single request goes, on a host whose experiment `checkout-v2` sets
`splitBy: user`, `selectByHeader: true` and a `match` on the cookie `beta`. The
first row that applies decides:

| Request | Goes to |
|---|---|
| `x-expo-experiment: checkout-v2` | the experiment |
| `x-expo-experiment: production` | production |
| cookie `beta=always` | the experiment |
| a bucket that the experiment owns | the experiment |
| anything else, also an unknown name | production |

The choices combine, and a name or a `match` rule does not count against the
[traffic budget](api.md#traffic-budget-of-a-host).

## Choose an experiment by name

Set `selectByHeader: true` on each experiment that may be chosen:

```yaml
--8<-- "examples/apply/select-by-header.yaml"
```

Then send its name, with or without the `experiment-dyn-` prefix:

```bash
curl -i -H 'x-expo-experiment: checkout-v3' https://api.example.com/cart
```

The response has the header `x-expo-served-by: experiment-dyn-checkout-v3`. Without
that header the name was not used: it is misspelled, the experiment is not
running, or it does not set `selectByHeader`. Such a request is routed as if it
named nothing.

`x-expo-experiment: production` forces production while at least one experiment on
the host sets `selectByHeader`. For that reason an experiment called `production`
cannot set it.

**Anyone who can send the header and guess a name reaches the experiment.** The
header is no access control. To let only internal clients choose, remove it at the
public Gateway *before* the route is picked. A filter in the `HTTPRoute` runs too
late for that. With Envoy Gateway:

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: ClientTrafficPolicy
metadata:
  name: no-experiment-choice
  namespace: production
spec:
  targetRefs:
  - group: gateway.networking.k8s.io
    kind: Gateway
    name: public
  headers:
    earlyRequestHeaders:
      remove:
      - x-expo-experiment
```

## Split by user

```yaml
--8<-- "examples/apply/sticky-canary.yaml"
```

The edge puts each user into one of 100 buckets and sends the bucket in the header
`x-expo-bucket`, `00` to `99`. An experiment with `trafficPercent: 10` owns 10 of
them:

- Raising the percentage adds buckets, and lowering it returns the ones that were
  added last. Everyone else stays where they are.
- Experiments on one host never own the same bucket. When one ends, the others keep
  theirs.
- An experiment keeps its buckets while its pods are not ready. Its users get
  production meanwhile, and then the same users return.
- `status.buckets` lists them.
- A request without a bucket goes to production, so an edge that fails exposes
  nobody.

### Set it up with Envoy Gateway

The chart `charts/expo-edge-buckets` installs a small Lua filter that sets the
bucket. Follow the steps in this order.

1. Allow Lua in Envoy Gateway, which is off by default:

    ```bash
    helm upgrade eg oci://docker.io/envoyproxy/gateway-helm \
      --version <installed version> --namespace envoy-gateway-system --reuse-values \
      --set config.envoyGateway.extensionApis.enableLua=true
    kubectl rollout restart deployment/envoy-gateway -n envoy-gateway-system
    kubectl rollout status deployment/envoy-gateway -n envoy-gateway-system
    ```

    !!! warning
        With Lua off, or when it refuses the filter, Envoy Gateway answers **every**
        request of the target with status 500. The chart does not install when it
        can see that Lua is off. Target one route first, not the Gateway.

2. Install the filter in the namespace of the route:

    ```bash
    helm install edge-buckets charts/expo-edge-buckets --namespace production \
      --set 'targetRefs[0].kind=HTTPRoute' --set 'targetRefs[0].name=api' \
      --set userIdHeader=x-user-id
    ```

3. Check that the policy is accepted and that the host still answers:

    ```bash
    kubectl get envoyextensionpolicy edge-buckets -n production \
      -o jsonpath='{.status.ancestors[*].conditions[?(@.type=="Accepted")].status}{"\n"}'
    curl -i -H 'Sec-Fetch-Mode: navigate' https://api.example.com/
    ```

    The first command prints `True`, and the response sets the cookie
    `expo-bucket`. An empty line means that Envoy Gateway has not reported yet,
    which can take some seconds after the restart in step 1; run it again.

4. Tell Expo that this route's edge sets the buckets. Until then an experiment with
   `splitBy: user` is not routed, and its status names the route and the
   annotation:

    ```bash
    kubectl annotate httproute api -n production expo.aleynikov.org/edge-buckets=true
    ```

To take it out again, first end the sticky experiments, then remove the annotation,
then `helm uninstall edge-buckets --namespace production`.

### Where the bucket comes from

The first of these that a request has:

1. **The cookie `expo-bucket`.** It holds only the bucket.
2. **A hash of the user ID header.** Any format works, such as a number, a UUID or an
   email address. Letter case and surrounding spaces do not matter.
3. **A random bucket, for a browser's page load only**
   (`Sec-Fetch-Mode: navigate`).

A page load without the cookie also sets it, so a visitor keeps the bucket after
login, although the user ID then gives another one. An API client that sends an ID
needs no cookie. A client that sends neither gets production, because nothing links
its requests.

The user ID header must be set by a party you trust, before the filter runs: a
proxy in front of the gateway, or Envoy Gateway's own authentication, which runs
before the filter. A header that the application adds is too late.

| Value of the chart | Default | Meaning |
|---|---|---|
| `targetRefs` | none, required | The routes or Gateways that get buckets. `kind` is `HTTPRoute` unless set |
| `userIdHeader` | `x-user-id` | Header with the user ID. Empty: use the cookie only |
| `cookie.maxAge` | `2592000` (30 days) | Lifetime in seconds. Make it longer than your experiments |
| `cookie.domain` | none | Set it to share the bucket among subdomains |

The cookie is `Secure`, so browsers keep it only over HTTPS.

### With another gateway

Expo depends only on the header. Any edge can set it, if it:

- removes the `x-expo-bucket` that a client sends;
- sets `x-expo-bucket` to two digits, always the same for one user, and evenly
  spread over `00` to `99`;
- does both before the route is picked;
- supports regular-expression header matches in an `HTTPRoute`, which the Gateway API
  leaves to the implementation.

Then add the annotation of step 4.

### See which traffic the experiment never gets

A request without a bucket always goes to production. So a clean experiment says
nothing about the clients that send such requests, and a bug that only they hit
stays hidden. Look at their share before you trust the result. Expo cannot report
it, because the controller does not see requests; the access log of the gateway can.

With Envoy Gateway, log the bucket and the rule that routed the request:

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyProxy
metadata:
  name: bucket-log
  namespace: production
spec:
  telemetry:
    accessLog:
      settings:
      - format:
          type: JSON
          json:
            host: "%REQ(:AUTHORITY)%"
            path: "%REQ(X-ENVOY-ORIGINAL-PATH?:PATH)%"
            status: "%RESPONSE_CODE%"
            agent: "%REQ(USER-AGENT)%"
            bucket: "%REQ(X-EXPO-BUCKET)%"
            rule: "%METADATA(ROUTE:envoy-gateway:resources)%"
        sinks:
        - type: File
          file:
            path: /dev/stdout
```

Create it in the namespace of the Gateway, and point
`spec.infrastructure.parametersRef` of the Gateway at it, with group
`gateway.envoyproxy.io` and kind `EnvoyProxy`. If the Gateway or its GatewayClass
has an `EnvoyProxy` already, add the fields there instead. These settings replace
the default access log, so keep the fields that your log tools read.

Then count, for each path, the requests that had no bucket and that no rule of the
experiment served. The second condition leaves out clients that chose the
experiment by name or by `match`, since it did serve them:

```bash
kubectl logs -n envoy-gateway-system -c envoy --since=1h --tail=-1 \
  -l gateway.envoyproxy.io/owning-gateway-name=public |
jq -rRn --arg host api.example.com --arg exp experiment-dyn-checkout-v2 '
  [inputs | fromjson? | select(.host == $host)
   | {path: (.path | split("?")[0]),
      missed: (.bucket == null and
               ((.rule[0].sectionName // "") | test("^expo-\($exp)-[0-9]+$") | not))}]
  | group_by(.path)[]
  | [.[0].path, length, (map(select(.missed)) | length)]
  | [.[0], .[1], .[2], "\(100 * .[2] / .[1] | round)%"] | @tsv'
```

The columns are the path, its requests, those that the experiment could not get, and
their share:

```
/cart	202	0	0%
/export	100	100	100%
/orders	3	2	67%
```

Read it by path, not as one total. Here a third of all requests have no bucket, but
the experiment never saw `/export` at all. Group by `.agent` instead to find the
clients. Paths that contain IDs need to be shortened first, or each is its own line.

On ingress-nginx there are no buckets, so no client is left out this way. There,
check [which paths the experiment served](howto-canary.md#see-what-the-experiment-served-on-ingress-nginx).

To close the gap, let a proxy that you trust set the user ID header, so that these
clients get buckets as well. If that is not possible, pin a few of them with `match`.

### Limits

- **An API with few large clients.** The filter always hashes the ID, but one ID
  gives one bucket, so all traffic of one client goes to one side. `trafficPercent`
  is a share of the buckets, not of the requests. With many users the two are close.
  With 20 customers and 10%, the experiment can get no customer at all, or the one
  that sends half of the requests. A better hash does not change this. Choose by
  what the edge knows:

    | The edge knows | Use | Result |
    |---|---|---|
    | The end users of each customer | `splitBy: user`, with `userIdHeader` set to the end user's ID | Close to the percentage. One customer sees both versions, but each of its users sees one |
    | Only the customer, who must see one version | `trafficPercent: 0` and `match` on a header that your proxy sets for the customers you pick, such as `x-beta: yes` | Exactly the customers you picked |
    | Only the customer, who may see both versions | `splitBy: request` | The exact percentage of requests, and nobody is pinned |

    If the IDs of end users are unique only within a customer, let a proxy that you
    trust join the two, for example `customer42:user1001`.

- **Clients that cannot be recognized.** An API client that sends no user ID and no
  cookie always gets production, because nothing links a retry to its first attempt.
  So the experiment gets less than `trafficPercent` of all requests, and is never
  tested with such clients: if they send half of the requests, 10% becomes about 5%.
  Browsers get the cookie on their first page load. To include API clients, let a
  proxy that you trust set the user ID header.
  [Measure their share](#see-which-traffic-the-experiment-never-gets) before you
  trust a clean result.
- **Not on ingress-nginx.** Expo rejects `splitBy: user` on the nginx backend. A
  canary Ingress has a single header rule, which `match` uses. There, pin the clients
  that you know with `match`.
- **One way to split per host.** A split by request would also send users that are
  pinned to production to its experiment. So experiments with a percentage must have
  the same `splitBy` on a host. The later one reports `SplitByConflict`. One with
  `trafficPercent: 0` can always join.
- **Changing `splitBy` moves users once,** and so does a cookie that expires or is
  deleted.
- **Two devices** of one person have the same bucket only when both send the user ID
  and no older cookie.
- **Caches.** A shared cache in front of the gateway can serve one side's page to
  everyone. Do not cache a split host by URL alone.
- **A policy on the route replaces one on the Gateway.** If a route has an
  `EnvoyExtensionPolicy` of its own, a filter that targets the Gateway does not run
  for it. Do not annotate such a route.
- **16 rules per route.** Each experiment adds one rule for its name, one for its
  buckets and one for `match`, and choosing production needs one per production rule
  with backends. Production rules with different filters or timeouts need separate copies. When
  all experiments use a name and buckets, and the production rules differ only in
  path and backend, this many fit:

    | Production rules | 1 | 2 | 3 | 4 | 5 | 6 | 7 |
    |---|---|---|---|---|---|---|---|
    | Experiments | 7 | 6 | 5 | 4 | 3 | 2 | 1 |

    An experiment that does not fit reports the number of rules it would need, and the
    route stays as it was.
