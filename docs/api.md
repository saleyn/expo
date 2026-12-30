# Experiment API Documentation

## Overview

The `Experiment` custom resource allows teams to run experimental/feature branch
code alongside production workloads in Kubernetes, with controlled traffic
routing and automatic cleanup.

## Experiment Resource

**API Group:** `expo.aleynikov.org`
**Version:** `v1`
**Kind:** `Experiment`

## Spec Fields

### Required Fields

- **branch** (string): Git branch name or image tag identifier (e.g.,
  `feature/checkout-v2`)
- **workloadType** (string): Type of workload to create: `Deployment` or
  `StatefulSet`

### Optional Fields

#### Deployment Configuration
- **image** (string): Container image URI. If omitted, the controller uses
  `ghcr.io/saleyn/expo:<branch>`, where each `/` in the
  branch becomes `-`: `feature/checkout-v2` gives `...:feature-checkout-v2`. The
  Helm chart uses `globals.registry` with the same `/`-to-`-` rule. See
  [Experiment File Reference](experiment-file.md#image)
- **replicas** (integer, default: 1): Number of pod replicas
- **config** (map of strings): Settings as key-value pairs. The controller
  writes them to the ConfigMap `<name>-config` and mounts it in the first
  container at `/etc/config`, one file per key. They are not set as
  environment variables. See [Experiment Configuration](config-overrides.md)

#### Traffic Control
- **traffic** (string, default: `none`): Traffic routing mode
  - `none`: Experiment pods isolated (no user traffic)
  - `split`: Manual canary through the cluster's traffic backend, an
    ingress-nginx canary Ingress or a Gateway API `HTTPRoute` (requires `host`;
    see [traffic backends](#traffic-backends))
- **experimentGroup** (string, kebab-case, up to 63 characters; gateway backend,
  split mode only): Experiments with the same group share one membership tag, so
  a request selected at the edge reaches the matching variant of every service it
  calls. It needs `--group-edge-isolation`. See [tag propagation](tag-propagation.md).
- **trafficPercent** (integer, range: 0-100): Percentage of traffic for split
  mode. When unset, split mode uses 1%, so an experiment that names no weight
  exposes as few users as possible. Other modes ignore it, and `expo lint` warns
  when it is set outside split mode
- **splitBy** (`request` or `user`, default: `request`; split mode only; `user`
  needs the gateway backend): What `trafficPercent` is a share of. With `user`, each
  user stays on one side. It needs an edge that sets the header `x-expo-bucket`, and
  the annotation `expo.aleynikov.org/edge-buckets: "true"` on the production
  `HTTPRoute`. See [Keep users on one side of a split](howto-pin-users.md)
- **router** (`external`; split mode only): Says that a proxy which Expo does not
  configure divides the traffic of `host`. Expo writes no routing, and publishes
  the host and the share on the experiment Service. When unset, the
  [traffic backend](#traffic-backends) of the cluster routes the experiment.
  `match`, `splitBy: user`, `selectByHeader` and `experimentGroup` cannot be
  combined with it. See
  [Let your own proxy divide the traffic](howto-external-router.md)
- **selectByHeader** (boolean, default: `false`; gateway backend, split mode only):
  Lets a request choose this experiment with the header
  `x-expo-experiment: <name>`. Anyone who can send the header can use it. See
  [Choose an experiment by name](howto-pin-users.md#choose-an-experiment-by-name)
- **match** (object, split mode only): Routes requests to the experiment before
  the `trafficPercent` weight applies. Requests that match neither rule still
  follow the weight. The two combine; they do not add up as one percentage. See
  [how the rules combine](#mode-split-manual-canary)
  - **header** (object): `name` and `value` (both required). A request whose
    header `name` equals `value` goes to the experiment. The value must be
    non-empty; ingress-nginx treats a header without a value as "always" or
    "never", so Expo does not allow that form. One header rule per experiment.
  - **cookie** (string): A cookie name. A request that carries the cookie with
    the value `always` goes to the experiment. Expo does not set the cookie: the
    client, the gateway or the application must set it.

#### Cluster & Environment
- **baselineSelector** (map): Label selector to identify production pods. The
  first matching pod's spec becomes the experiment's pod template: node-specific
  fields (`nodeName`, `priority`, ephemeral containers, the injected
  `kube-api-access-*` token volume) are dropped, and `image`, when set, replaces
  the image of the main container: the one that the pod's
  `kubectl.kubernetes.io/default-container` annotation names, else the first.
  The baseline pod's labels are not copied, so production Services never select
  the experiment's pods. Pods labelled `experiment` are never treated as baseline
  pods
- **targetClusters** ([]string): Clusters where experiment runs (empty = all
  clusters)
- **host** (string): Hostname that split mode weights; the production Ingress or `HTTPRoute` must serve it

#### Lifecycle Management
- **enabled** (boolean, default: true): Whether you want the experiment to run.
  Set to false to disable and cleanup. Expo never changes this field, so it can
  read `true` on an experiment that Expo stopped; `status.phase` says whether it
  runs. See [Cleanup](#cleanup)
- **ttl** (string): Time-to-live (e.g., `7d`, `48h`, `1h30m`), counted from
  the experiment's creation. After TTL expires, experiment auto-disables. The
  value must be a positive duration in one of two forms:
  - **One number and one unit:** a number, decimals allowed, followed by `d`
    (24 hours), `h`, `m` or `s`. Examples: `7d`, `1.5d`, `48h`, `30m`, `90s`.
  - **A Go duration:** one or more number-unit pairs with the units `h`, `m`,
    `s`, `ms`, `us` (or `µs`) and `ns`, as Go's `time.ParseDuration` reads
    them. Examples: `1h30m`, `2h45m30s`, `1.5h`. `d` is not a unit in this
    form, so `2d12h` is refused; write `60h` instead.

  Values that are zero or negative (`0s`, `-1h`), carry spaces or other units
  (`7 days`, `1w`), or exceed about 290 years are refused. Admission refuses
  them, `expo lint` reports them, and the controller reports a stored one as
  the spec error `TTLError` rather than letting the experiment run without
  expiry

#### Git Webhook Integration
- **disableOnMerge** (boolean): Disable the experiment when a merge event for
  its branch reaches the git webhook server. A pull request closed without
  merging disables nothing. A branch-delete event disables every experiment of
  the branch, whatever this field says. See [Webhook Setup](webhook-setup.md).
- **gitProvider** (string): Git provider type (`github`, `gitlab`, `gitea`).
  When set, the git webhook server applies only events that arrive on that
  provider's endpoint.
- **repository** (string): The repository whose events apply, as `owner/name`
  (a URL such as `https://github.com/owner/name` works too; case is ignored).
  When unset, an event for the branch from any repository applies, so set it
  when one webhook secret serves several repositories.
- **gitWebhookSecret** (string): Informational reference to a webhook secret.
  The controller does not read it; the git webhook server checks signatures
  with one secret per provider, set on the manager.

## Status Fields

- **phase** (string): Current lifecycle phase
  - `Pending`: Initial state, reconciliation in progress. Also a split
    experiment that has no ready pod yet, or, on the gateway backend, whose
    route no parent Gateway accepts yet or whose parent is not `Programmed`;
    no split routing is written until all of these hold (see `TrafficRouted`)
  - `Running`: Pods are running and healthy
  - `Disabled`: Experiment disabled, resources being cleaned up
  - `Failed`: Reconciliation failed

- **podsReady** (string): Human-readable pod readiness (e.g., `2/2`). Unset while
  the experiment is disabled, because it has no pods then
- **trafficServing** (string): Actual traffic percentage being served (e.g.,
  `10%`). With `router: external`, the share that Expo published
- **buckets** ([]integer): The user buckets, 0 to 99, that an experiment with
  `splitBy: user` owns on its host
- **conditions** ([]Condition): Detailed status conditions (see Status
  Conditions section below)
- **traffic** (object): Observed traffic routing facts
  - **backend** (string): The traffic backend in effect, `nginx` or `gateway`, or
    `external` for a split with `router: external`
  - **route** (object): The production `HTTPRoute` that was examined. Set only in
    `split` mode under the gateway backend, when a route matches the host
    - **name** (string): The route's name
    - **parentRef** (string): The parent Gateway that was examined, as
      `namespace/name`
- **message** (string): Why the experiment waits, failed or was stopped. Empty
  while it is `Running`, and after `enabled: false`
- **autoDisabled** (object): Set when a merge or a deletion of the branch stopped
  the experiment: `reason` (`merge` or `branch_delete`), `branch` and `time`
- **observedGeneration** (integer): Reflects the generation of the most recently
  observed Experiment

## Status Conditions

Conditions provide detailed diagnostic information about experiment state and
health. Each condition has:
- **Type**: The condition name
- **Status**: `True`, `False`, or `Unknown`
- **Reason**: Machine-readable reason for the condition
- **Message**: Human-readable explanation
- **LastTransitionTime**: When the condition last changed

### ControllerActive

Indicates whether the experiment controller is actively reconciling this
experiment.

| Field | Value |
|-------|-------|
| **True** | The controller has reconciled the experiment |
| **Reason** | `Reconciling` |
| **Watch For** | The condition is missing on a new experiment: no controller has picked it up, or the experiment does not target this cluster. The controller never sets it to `False`, so it stays `True` when the controller stops; see [Metrics](metrics.md#upstream-metrics) to watch the controller itself |

### SpecValid

Indicates whether the experiment specification is valid and passes all
validation rules.

| Field | Value |
|-------|-------|
| **True** | Experiment name, cluster targeting, baseline selector, and traffic configuration are all valid |
| **False** | One or more validation checks failed |
| **Reason** | One of: `Valid`, `NameError`, `TTLError`, `ClusterTargetingError`, `BaselineSelectorError`, `BaselineVolumeError`, `ImagePolicyError`, `TrafficLimitError` |
| **Watch For** | SpecValid=false with reason `BaselineSelectorError` means no pods match the selector; `BaselineVolumeError` means the baseline pod mounts a writable persistent volume claim and the manager runs without `--allow-baseline-claims`, or it mounts a volume at `/etc/config` while `config` is set; `ClusterTargetingError` means `targetClusters` names a cluster that is not in `--valid-cluster-names`; `ImagePolicyError` means `image` is outside `--allowed-image-registries`; `TrafficLimitError` means `trafficPercent` is above `--max-traffic-percent`; `TTLError` means `ttl` is not a positive duration; `NameError` means the name is longer than 59 characters (52 for a StatefulSet), so the experiment Service or the StatefulSet's pod names would exceed 63 |

A spec error takes the experiment out of production traffic: its split routing
is removed. Its workload keeps running without traffic. A failure to list the
baseline pods is not a spec error; the pass is retried and the experiment keeps
running. The controller does not watch the baseline pods, so an experiment that
failed because of its baseline is checked every 30 seconds, and recovers when
the baseline is back. A
`Failed` experiment still expires at the end of its `ttl`.

The name prefix is not part of these checks. Admission and `expo lint` refuse a name
that does not start with `experiment-dyn-`, but the controller itself accepts any name.

### ConfigValid

Tells whether the ConfigMap for `config` was written.

| Field | Value |
|-------|-------|
| **True** | The ConfigMap is in place, or `config` is empty. Reason `ConfigReady` |
| **False** | The ConfigMap could not be written. Reason `ConfigMapError`; `ResourcesCreated` is `False` too, with reason `ConfigError` |

### ResourcesCreated

Indicates whether the Kubernetes resources (ConfigMap, Deployment/StatefulSet)
have been successfully created.

| Field | Value |
|-------|-------|
| **False (pending)** | Resources being created; no pods running yet |
| **False (error)** | The API server refused an object, or an object with its name belongs to something else |
| **True** | All required resources created. Whether their pods are ready is reported by `Ready` |
| **Reason** | One of: `CreatingResources`, `ConfigError`, `WorkloadError`, `DeploymentReady` |
| **Watch For** | ResourcesCreated=false with reason `WorkloadError` → the message has the error. An image that cannot be pulled does not show here but in `Ready`, as `PodsNotReady` |

### TrafficRouted

Indicates whether traffic routing is properly configured according to the
experiment's traffic mode.

| Field | Value |
|-------|-------|
| **True (none mode)** | No routing needed; condition satisfied immediately |
| **True (split)** | Service and routing in place. In split mode the message names the backend, for example `(backend: gateway)`, and True means that at least one pod of the experiment is ready. Under the gateway backend, True also means that a parent Gateway accepted the `HTTPRoute` and is `Programmed` for it, and that the listener the route names is `Programmed` too. A parent Gateway object that cannot be found is not `Programmed`, so the experiment waits |
| **False (pending)** | Waiting for routing configuration to complete |
| **False (error)** | Traffic routing failed or conflicts detected |
| **Reason** | One of: `NoTrafficMode`, `SpecInvalid`, `HostBudgetExceeded`, `SplitByConflict`, `RouterConflict`, `WorkloadNotReady`, `SplitterNotReady`, `NoMatchingIngress`, `NoMatchingRoute`, `ParentNotAccepted`, `ParentNotProgrammed`, `CRDsMissing`, `TrafficConfigError`, `TrafficError`, `TrafficReady`, `Delegated` |
| **Watch For** | TrafficRouted=false with reason `HostBudgetExceeded` → the split shares of the experiments on this host, with this one's, exceed the [budget of the host](#traffic-budget-of-a-host), 20% by default. Reason `SplitByConflict` → another experiment on the host has a different `splitBy`; see [the limits](howto-pin-users.md#limits). Reason `SpecInvalid` → a spec error took the experiment out of traffic; see `SpecValid`. Reason `TrafficConfigError` → the cluster cannot route this experiment as written, for example several `HTTPRoute`s list its host under the gateway backend |

In split mode on either backend, `WorkloadNotReady` means that no pod of the
experiment is ready. A Service without a ready pod would fail every request it
got, so the canary Ingress or the route weights are not written, and are
removed again if every pod stops being ready. The experiment is `Pending`, and
`Ready` reads `PodsNotReady`. The workload watch reconciles the experiment when
a pod becomes ready. Under the gateway backend a route problem below is
reported first.

With [`router: external`](howto-external-router.md), two more reasons exist:

| Reason | Meaning |
|--------|---------|
| `Delegated` | `TrafficRouted=True`. The share is published on the experiment Service. Expo does not see whether the external router applies it |
| `RouterConflict` | `TrafficRouted=False`. Another experiment takes a share of the host through the other kind of router: one uses `router: external`, and the other the backend of the cluster. The one that came later is refused, and starts when the other one ends |

Under the nginx backend, `NoMatchingIngress` means that no production Ingress in
the cluster serves the experiment's `host`, for example because of a typo.
ingress-nginx ignores a canary that has no production Ingress to merge with, so
the experiment gets no traffic and is `Failed`. The controller looks again every
30 seconds.

`SplitterNotReady` appears on a host that several experiments share under the
nginx backend. It means that no pod of the host's splitter, the Deployment that
divides the canary traffic among them, is ready. One of the experiments gets its
share directly meanwhile, and the message names it. The others are `Pending`,
and start when a pod of the splitter is ready. An experiment that joins a shared
host also waits with this reason while the splitter rolls out the new split, so
that the others never get more than their shares in the meantime.

Under the gateway backend, more reasons explain `TrafficRouted=False`:

| Reason | Meaning |
|--------|---------|
| `NoMatchingRoute` | No `HTTPRoute` in the namespace lists the host |
| `ParentNotAccepted` | The route is not weighted yet, because no parent Gateway reports `Accepted=True` for it, so no traffic flows yet. The message names the parent. The experiment is `Pending`, not `Failed`. The route keeps its platform rules, with no split weights, until a parent accepts it. The controller applies the weights then, and the condition recovers on its own |
| `ParentNotProgrammed` | A parent accepts the route, but the parent Gateway, or the listener the route names, is not `Programmed`. The experiment is `Pending`, and the route keeps its platform rules until the Gateway is `Programmed`. Changes to the Gateway's status reconcile the experiment |
| `CRDsMissing` | The cluster stopped serving the `HTTPRoute` kind while the controller was running |

With these reasons and with `TrafficConfigError`, a route that the experiment had
weighted before gets its original weights back, so a `Failed` experiment takes no
traffic.

The controller emits a Kubernetes Event when the status or reason of
`TrafficRouted` changes. `kubectl describe experiment <name>` lists them.

### RestoreSkipped

Under the gateway backend, tells that a production `HTTPRoute` did not get back all
that it had before the experiment, because someone else changed it meanwhile. The
condition is absent when nothing was skipped.

| Field | Value |
|-------|-------|
| **True** | The message names the route, the rule and what was left. It also names other experiments that the changed route cannot take any more |
| **Reason** | `RouteChanged` |
| **Watch For** | Check the weights of the rule. See [What happens to the route when an experiment ends](howto-gateway-backend.md#what-happens-to-the-route-when-an-experiment-ends) |

It does not affect `Ready`. It stays until the experiment is started again, and a
warning Event with the reason `RestoreSkipped` has the same message.

### Ready

Aggregate condition indicating the experiment is fully ready and running.

| Field | Value |
|-------|-------|
| **True** | SpecValid=true AND ResourcesCreated=true AND TrafficRouted=true AND the pods are healthy: the rollout of the current spec is complete and the desired number of pods are ready |
| **False** | One or more prerequisites not met |
| **Reason** | One of: `Ready` (all prerequisites met), `PrerequisitesPending` (a condition above is not true), `PodsNotReady` (only the pods are missing; the message has the counts) |
| **Watch For** | Ready=false with PrerequisitesPending → experiment is still starting up, or a prerequisite failed after it was ready; check individual conditions for specific issues. Ready=false with `PodsNotReady` is normal during a rollout; if it lasts, check the pods. Pods of an earlier revision do not count, so a new image that crashes shows here even while old pods run |

### Status Condition Examples

**Healthy, fully ready:**
```
Name                 Ready
Type                 Ready
Status               True
Reason               Ready
Message              Experiment is ready and running
LastTransitionTime   2026-12-21T12:34:56Z

Name                 SpecValid
Status               True
Reason               Valid
Message              Experiment specification is valid

Name                 ResourcesCreated
Status               True
Reason               DeploymentReady
Message              Workload created

Name                 TrafficRouted
Status               True
Reason               TrafficReady
Message              Traffic routing configured for mode: split (backend: nginx)
```

**Problem: Invalid baseline selector:**
```
Name                 Ready
Status               False
Reason               PrerequisitesPending
Message              Waiting for all prerequisites...

Name                 SpecValid
Status               False
Reason               BaselineSelectorError
Message              no pods found matching baseline selector: map[app:nonexistent]
```

**Problem: Over the traffic budget of the host:**
```
Name                 TrafficRouted
Status               False
Reason               HostBudgetExceeded
Message              Host api.example.com has 15% of its 20% traffic budget in use; this experiment needs 10%
```

## Examples

The examples are experiment files, the format you write and give to
`expo apply` or the `expo-experiments` chart. A file holds the `spec` fields at
the top level, plus an optional `name` and `namespace`. See
[Experiment File Reference](experiment-file.md).

### Minimal Experiment (no user traffic)

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
```

**Result:** 1 replica of the `feature/checkout-v2` branch, no user traffic.
There is no expiry: `ttl` is optional and not set here, so the experiment
stays until you disable it or delete it.

`expo apply -f checkout-v2.yaml` stores this Experiment. The name comes from
the branch, and the defaults are filled in:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
  namespace: production
spec:
  branch: feature/checkout-v2
  enabled: true
  replicas: 1
  traffic: none
  workloadType: Deployment
```

This is the object that `kubectl get experiment -o yaml` prints, and the form
plain `kubectl apply` needs. `expo apply --dry-run` prints it without applying.

### Experiment with Configuration

```yaml
# payment-retry.yaml
branch: feature/payment-retry
replicas: 2
config:
  FEATURE_FLAG_PAYMENT_RETRY: "true"
  LOG_LEVEL: debug
ttl: 24h
```

**Result:** 2 replicas, with the `config` keys as files under `/etc/config`.
The experiment is disabled after 24 hours.

### Canary Experiment

```yaml
# checkout-canary.yaml
name: checkout-canary
branch: feature/checkout-v2
replicas: 2
traffic: split
trafficPercent: 5
host: api.staging.example.com
ttl: 7d
```

**Result:** The Experiment `experiment-dyn-checkout-canary` gets 5% of the
traffic for the host, and production keeps 95%. Change the share live with
`expo set-traffic experiment-dyn-checkout-canary --percent 20`. More than 20%
needs a higher [traffic budget](#traffic-budget-of-a-host).

### StatefulSet Experiment

```yaml
# db-schema-migration.yaml
name: db-schema-migration
branch: feature/db-migration
workloadType: StatefulSet
replicas: 2
baselineSelector:
  app: database
```

**Result:** Stateful pods with ordinal names
(`experiment-dyn-db-schema-migration-0`, `experiment-dyn-db-schema-migration-1`),
using the pod template of a production pod labeled `app: database`. Without
`image`, the template keeps the production image.

### Cluster-Targeted Experiment

```yaml
# perf-test.yaml
name: perf-test
branch: feature/perf-optimization
clusters:          # short for targetClusters
  - staging-eu
  - staging-us
traffic: none
ttl: 2h
```

**Result:** Applied to every cluster, it runs only where the controller's name
is staging-eu or staging-us. See
[Multi-cluster deployment](deployment.md#multi-cluster-deployment).

## Traffic Modes in Detail

### Mode: `none` (Default)

- Experiment pods are labeled `experiment=true` and `experiment-name=<name>`
- Production Service does **not** select experiment pods
- Use for: Initial validation, logging inspection, metrics gathering
- No traffic exposure needed

### Mode: `split` (Manual Canary)

- Creates the experiment Service and weights the host's traffic through the
  cluster's [traffic backend](#traffic-backends)
- Requires `host` field (hostname for routing)
- Several experiments can use `split` on one hostname. Together, or alone, they
  get at most 20% of its traffic, unless the operator allows more; see
  [Traffic budget of a host](#traffic-budget-of-a-host)
- `trafficPercent` sets the weight (range 0-100); when unset, the weight is 1%
- Adjust live by patching `trafficPercent`
- **Match rules for pinning.** Set `spec.match` to send requests that carry a
  given header value, or a given cookie, to the experiment regardless of the
  weight. Example:

  ```yaml
  spec:
    traffic: split
    trafficPercent: 5
    host: api.example.com
    match:
      header:
        name: X-Experiment
        value: checkout-v2
      cookie: exp-checkout
  ```

  Header rules are checked first, then the cookie, then the weight. A test
  client can send `X-Experiment: checkout-v2`, or the cookie `exp-checkout=always`,
  to reach the experiment every time. Matching uses only what the edge Ingress
  sees, so the rules apply to requests that enter through `host` and nowhere
  else. IP-address and query-parameter routing are not supported.
- **How match and trafficPercent combine.** The match rules are checked first.
  A request that matches a rule always goes to the experiment. `trafficPercent`
  is then applied only to the requests that matched no rule. So the experiment's
  overall share is:

  `share = matched + trafficPercent × (1 − matched)`

  where `matched` is the fraction of requests that match a rule. Example: if 0.5%
  of requests are QA testers who send the header, and `trafficPercent` is 5, the
  experiment gets 0.5% + 5% × 99.5% ≈ 5.5% of requests. The weight is not
  reduced by the pinned requests, and the pinned requests are not counted
  against the weight. Setting `trafficPercent: 0` gives a pinned-only experiment:
  only requests that match a rule reach it.
- **Limitation: no percentage inside a match.** `trafficPercent` never applies
  to matched requests. A request that matches a rule always reaches the
  experiment, so `match` plus `trafficPercent: 5` means "all matched requests,
  plus 5% of the rest". It cannot mean "5% of the matched requests". The
  ingress-nginx canary annotations allow one weight and one set of match rules,
  and the weight is checked only after the rules. Use `trafficPercent: 0` with
  `match` when you need the pinned-only form.
- **Options for a percentage of matched requests (not implemented):** the
  gateway backend could express it, because a Gateway API rule that matches the
  header can list two weighted backends. A field for it, for example
  `matchPercent`, would work only under that backend, so admission and
  `expo lint --traffic-backend nginx` would reject it on ingress-nginx clusters
  rather than ignore it, as they already do for `experimentGroup`.

- **One user, one side.** By default each request is chosen independently, so a
  user can get both versions. With `splitBy: user`, on the gateway backend,
  `trafficPercent` is a share of the users instead, and each of them stays on one
  side. See [Keep users on one side of a split](howto-pin-users.md).
- **Choosing by name.** With `selectByHeader: true`, on the gateway backend, a
  request with the header `x-expo-experiment: <name>` reaches the experiment, and
  `x-expo-experiment: production` reaches production. The name comes before `match`,
  and `match` before the buckets or the weight.
- **The split happens at the edge.** The traffic backend weights requests that
  enter through `host`. Calls the experiment makes to other services, and calls
  other services make to the experiment, are not weighted: they go to production
  unless the other side is also serving the experiment, or the experiments share
  an `experimentGroup` on the gateway backend. See
  [tag propagation](tag-propagation.md). A contract
  change (for example, a new response schema) therefore reaches a downstream
  caller only for the share of requests that happened to hit the experiment at
  the edge. Test such changes with the downstream service in the same experiment.
- Use for: Gradual traffic exposure, manual monitoring before full rollout

```bash
# Start canary
kubectl patch experiment experiment-dyn-checkout-v2 --type merge -p '{"spec":{"traffic":"split","trafficPercent":5}}'

# Increase traffic
kubectl patch experiment experiment-dyn-checkout-v2 --type merge -p '{"spec":{"trafficPercent":15}}'

# Stop canary
kubectl patch experiment experiment-dyn-checkout-v2 --type merge -p '{"spec":{"traffic":"none"}}'
```

Switching from `split` to `none` removes the experiment's routing: the canary Ingress is deleted, or the `HTTPRoute` is restored.

#### Traffic budget of a host

As a safety measure, the `split` experiments on one host get at most 20% of its
traffic in total. This also holds for a single experiment. One that would exceed
the budget is `Failed` with reason `HostBudgetExceeded` and gets no traffic.

The share is refused, not capped. If you raise the `trafficPercent` of a running
experiment over the budget, it loses the share it had, and production serves
those requests until you lower it again. The refusal shows in the status, in an
Event and in the metric `expo_experiment_condition_reason`. `expo lint` and
admission do not check the budget, because it depends on the other experiments
in the cluster. `expo set-traffic` succeeds, so check the status after it.

The budget covers the experiments of one namespace. Synced-mode experiments have
no `Experiment` object, so their share is not counted. Under `nginx`, give a
synced experiment a host of its own: ingress-nginx accepts one canary per host.

The operator of an application can allow more, or less, for that application
with an annotation on its production Ingress (`nginx` backend) or `HTTPRoute`
(`gateway` backend):

```bash
# nginx backend
kubectl annotate ingress checkout -n production \
  expo.aleynikov.org/max-traffic-percent=50

# gateway backend
kubectl annotate httproute checkout -n production \
  expo.aleynikov.org/max-traffic-percent=50
```

Each backend reads only its own kind of object. When you switch backends, set the
annotation on the other kind too.

The budget also limits experiments with `router: external`, by the share that Expo
publishes. The annotation counts for them in the same way. A host with no
production Ingress or `HTTPRoute` has the default of the cluster.

- The value is a whole number from 0 to 100. Any other value is ignored, the
  default applies, and the message of a refused experiment says so.
- It applies to every host of that object. When several objects serve a host, the
  lowest annotated value counts.
- An experiment cannot raise its own budget. Give experiment authors no write
  access to production Ingresses and `HTTPRoute`s, or they can.
- A change takes effect within 30 seconds under `nginx`, and at once under
  `gateway`. When the budget is lowered below what an experiment has, that
  experiment is taken out of traffic.
- Requests that a `match` rule or the header `x-expo-experiment` selects do not
  count. With `splitBy: user`, each percent is one of the 100 user buckets.

A cluster can have another default than 20%. Set the manager flag
`--default-host-traffic-percent`, or the chart value
`manager.defaultHostTrafficPercent`, to a number from 0 to 50. At 0, only
annotated applications can have `split` experiments with a share. A value over 50
is refused at startup, so that production keeps at least half of its traffic
unless the operator of an application allows otherwise.

The flag `--max-traffic-percent` is a separate limit: it caps the
`trafficPercent` of each single experiment, and no annotation raises it.

#### Traffic backends

The cluster operator picks how split mode is realized, with the manager's
`--traffic-backend` flag. The experiment file is the same on every backend:
`traffic`, `trafficPercent`, `host` and `match` mean the same thing, and no
field names a backend.

One experiment can opt out of the backend with `router: external`. A proxy of your
own then divides the traffic of its host; see
[Let your own proxy divide the traffic](howto-external-router.md).

| Backend | What the controller does | Prerequisites |
|---|---|---|
| `nginx` (default) | Creates a canary Ingress `<name>-canary` with ingress-nginx canary annotations. ingress-nginx merges it with the production Ingress for `host`. Several experiments on one `host` share one canary Ingress, which sends their traffic to a splitter Deployment `expo-split-<hash>`; one of them can set `match`. | ingress-nginx, and a production Ingress for `host` |
| `gateway` | Adds the experiment Service to the production `HTTPRoute` for `host`, and restores the route when the experiment stops. It never creates or deletes a route. With `experimentGroup`, it also adds tag rules to the `internal` route. | Gateway API CRDs, a Gateway implementation, and exactly one `HTTPRoute` in the experiment's namespace that lists `host` in `spec.hostnames` and is not annotated `expo.aleynikov.org/tag-role: internal` |
| `auto` | Resolves once at startup to `gateway` when the cluster serves `HTTPRoute` (`gateway.networking.k8s.io/v1`), and to `nginx` otherwise. The resolved backend is in the manager log and the `TrafficRouted` message. | |

> **ingress-nginx is retired.** Kubernetes ended its maintenance in March 2026,
> with no security fixes after that; see the
> [announcement](https://www.kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/).
> For new installations use `gateway`. See
> [Switch to the gateway backend](howto-gateway-backend.md).

An explicit `--traffic-backend=gateway` on a cluster without the `HTTPRoute`
kind stops the manager at startup.

**How the gateway backend changes the route.** Gateway API sends a request to
the older route when two routes match it equally, so a separate experiment route
would get no traffic. The controller edits the production route instead:

- In each rule with backends, every production weight `w` becomes
  `w × (100 − trafficPercent)` and the experiment Service is added at
  `trafficPercent × W`, where `W` is the sum of the production weights. The
  experiment gets `trafficPercent`% of every path the route serves, as with the
  nginx canary, and production backends keep their ratios. Redirect rules are
  left alone.
- When several experiments share the host, each has its own backend at its own
  `trafficPercent × W`, and production weights become `w × (100 − S)`, where `S`
  is the sum of the percentages. For example, experiments at 5 and 10 turn a
  production weight of 1 into 85, next to 5 and 10.
- `match` adds a rule named `expo-<name>-<n>` that copies the matches of the
  weighted rules with the header added and routes only to the experiment. The copy
  has one more header match, so Gateway API prefers it for matching requests. One
  added rule covers all production rules with the same filters and timeouts, up to
  64 matches.
- `selectByHeader` adds such a rule for the header `x-expo-experiment`, and one named
  `expo--production-<n>` for each production rule, for requests that choose
  production.
- `splitBy: user` adds such a rule for the buckets of the experiment, and leaves the
  weights of the production rules as they are.
- The original weights are recorded in the route's
  `expo.aleynikov.org/split` annotation. When the experiment is disabled,
  expires, is deleted or leaves split mode, the controller removes its backends
  and rules and restores those weights. A rule whose backends someone else replaced
  in the meantime keeps their version. A restore that is not complete is reported in
  [`RestoreSkipped`](#restoreskipped).

Gateway API caps a weight at 1,000,000, and a route at 16 rules with fewer than 128
matches in total. A rule whose weights already sum above 10,000, or an experiment
that would need more rules or matches, is reported as `TrafficConfigError` and the
route is not changed.

The cookie rule becomes a `Cookie` header match with a regular expression for
`<cookie>=always`. Regular-expression header matching is Extended support in
Gateway API, so check that your implementation supports it before relying on
`match.cookie` or `splitBy: user`. Exact header matches and weights are Core support.

**GitOps.** The controller edits a route it does not own. A GitOps tool that
manages the production route with self-heal reverts the experiment's weights,
and the controller re-applies them. Tell the tool to ignore the route's rules,
for example in Argo CD:

```yaml
spec:
  ignoreDifferences:
    - group: gateway.networking.k8s.io
      kind: HTTPRoute
      jsonPointers:
        - /spec/rules
        - /metadata/annotations/expo.aleynikov.org~1split
  syncPolicy:
    syncOptions:
      - RespectIgnoreDifferences=true
```

**Switching backends.** Disable running split experiments first, or let them
expire. Each backend undoes only its own routing.

Example: the experiment file below runs unchanged on either backend.

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
traffic: split
trafficPercent: 10
host: api.example.com
```

Under `nginx` it produces the Ingress `experiment-dyn-checkout-v2-canary` with
`canary-weight: "10"`. Under `gateway`, with a production route that sends
`api.example.com` to one Service, that rule becomes the production Service at
weight 90 and `experiment-dyn-checkout-v2-svc` at weight 10.

## Lifecycle

### Creation

1. User creates Experiment resource
2. Controller validates gating conditions
3. Controller creates ConfigMap (if config specified)
4. Controller creates Deployment/StatefulSet
5. In split mode, the controller adds the finalizer `expo.aleynikov.org/routing`
   and waits for a ready pod before it writes the split routing
6. Status updates to `Running`

### Runtime

- Pods run experimental code alongside production
- Status reflects pod readiness and traffic serving
- User can patch resource to adjust replicas, traffic, config

### Cleanup

**Automatic (TTL):**
- Experiment auto-disables after TTL expires
- All resources removed in single reconciliation
- Raising `ttl` beyond the experiment's age starts it again

**Automatic (git webhook):**
- The branch is deleted, or merged with `disableOnMerge: true`
- `status.autoDisabled` records the event. It stops the experiment until
  `expo enable <name>`, a change of `branch`, or `enabled: false` followed by
  `true`. A later merge or deletion event stops it again

An automatic stop sets `status.phase` to `Disabled` and leaves `spec.enabled` as
it was applied. Applying the same file again, a Helm upgrade or a GitOps sync
therefore does not restart the experiment, and a self-healing GitOps tool sees no
drift. The record is lost when the Experiment is deleted and created again.

**Manual:**
- Set `enabled: false`
- Delete resource with `kubectl delete experiment <name>`. A split experiment
  keeps its finalizer until the controller has removed its routing, so no route
  sends traffic to its Service after Kubernetes deletes it

**With `router: external`**, the pods and the Service stay for the drain time after
the share became 0, 30 seconds by default. See
[When an experiment ends](howto-external-router.md#when-an-experiment-ends).

**Leaving the cluster:** when a change to `targetClusters` drops the cluster,
the controller there removes the experiment's workload, routing, Service and
ConfigMap, as for a disabled experiment.

## Best Practices

1. **Start with traffic: none** - Validate logs and metrics before exposing to
   users
2. **Use realistic replicas** - Mirror production replica count for accurate
   testing
3. **Set appropriate TTL** - Prevent forgotten experiments accumulating
4. **Use baselineSelector** - Copy production pod template for infrastructure
   parity
5. **Isolate writes** - Use feature flags or staging databases to prevent data
   corruption
6. **Document branch naming** - Use `feature/`, `bugfix/` prefixes for clarity
7. **Monitor status** - Watch `phase`, `message`, and conditions for issues

## Troubleshooting

### Experiment stuck in Pending

Check status.message:
```bash
kubectl describe experiment <name>
```

Common causes:
- Image pull failure (branch not built or not pushed)
- ConfigMap creation failed
- Permission/RBAC issues

### Traffic not routing (split mode)

- Verify `host` field matches the production Ingress or `HTTPRoute` hostname. The
  reason `NoMatchingIngress` or `NoMatchingRoute` means that none has it
- Check that the shares of the `split` experiments on one host add up to no more
  than its [traffic budget](#traffic-budget-of-a-host), 20% by default. If
  they add up to more, the reason is `HostBudgetExceeded`
- Confirm pods pass readiness probe: `TrafficRouted` reads `WorkloadNotReady`
  until one pod is ready, and no split routing is written before then
- Check which backend the manager runs: the `TrafficRouted` message names it
- Under the gateway backend, the `TrafficRouted` reason names the problem.
  `NoMatchingRoute`: no `HTTPRoute` lists the host. `ParentNotAccepted`: the
  route's Gateway has not accepted it, and the experiment stays `Pending`.
  `ParentNotProgrammed`: the Gateway, or the listener the route names, is not
  `Programmed` yet.
  `TrafficConfigError`: several routes list the host, or the route's weights or
  rule count are past Gateway API limits.
  List the candidates with
  `kubectl get httproute -n <namespace> -o custom-columns=NAME:.metadata.name,HOSTS:.spec.hostnames`
- With `splitBy: user`, `TrafficConfigError` can also mean that the route lacks the
  annotation `expo.aleynikov.org/edge-buckets`, and `SplitByConflict` that another
  experiment divides the host by request. See
  [Keep users on one side of a split](howto-pin-users.md)
- With `experimentGroup`, the error can also name the manager flag, a missing
  `expo.aleynikov.org/tag-role` annotation, a missing edge strip, or the internal
  route. The [tag propagation guide](tag-propagation.md#troubleshooting) lists
  each message and its fix

### High pod restart rate

- Check ConfigMap mounting (verify volume mount syntax)
- Inspect pod logs: `kubectl logs <pod-name>`
- Review branch code for crashes

## API Compatibility

- Stable: v1
- Fully supported across Kubernetes 1.20+

