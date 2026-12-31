# Architecture

This page describes how Expo is built: its parts, how an experiment moves
through them, and the design decisions behind each one. It is written for
contributors and for operators who need to know what the controller does in
their cluster. For the fields of the API, see the [API reference](api.md); for
the experiment file, see the [Experiment file reference](experiment-file.md).

## What Expo does

Expo runs a feature branch next to production in the same cluster. An
`Experiment` resource names the branch and how much production traffic it may
see. The controller creates the branch's workload, and routes no traffic to it
or a weighted share of a host's traffic. When
the experiment ends, because it was disabled, its TTL expired, its branch was
merged or deleted, or it was deleted, the controller removes what it created and
undoes any change it made to production routing.

## Components

```mermaid
flowchart LR
  dev([Developer or CI])
  git[(Git repository<br/>experiment files)]
  provider([Git provider<br/>GitHub, GitLab, Gitea])
  prom([Prometheus<br/>ServiceMonitor])

  subgraph client[Client side]
    cli[expo CLI<br/>lint, apply, list,<br/>set-traffic, disable]
    gitops[GitOps tool<br/>for example Argo CD]
    chart[expo-experiments<br/>Helm chart]
  end

  subgraph cluster[Kubernetes cluster]
    api[(API server<br/>Experiment CRD)]
    synced[Synced workloads<br/>experiment-syn-NAME]
    subgraph manager[Expo controller manager]
      hook[Git webhook server]
      rec[Experiment reconciler]
      router{{Traffic router<br/>nginx or gateway}}
      metrics[Metrics endpoint<br/>expo_ series and controller-runtime]
    end
    owned[Owned objects<br/>ConfigMap, Deployment or StatefulSet,<br/>Service, canary Ingress]
    route[Production HTTPRoute<br/>gateway backend only]
    gw[Parent Gateway<br/>gateway backend only]
  end

  dev --> cli
  dev --> git
  git --> gitops --> chart
  cli -->|apply| api
  chart -->|dynamic| api
  chart -->|synced| synced
  api -->|watch| rec
  rec --> owned
  rec --> router
  router --> owned
  router -->|weights| route
  route -->|watch| rec
  gw -->|watch| rec
  provider -->|events| hook
  hook -->|disable| api
  rec -->|counters| metrics
  hook -->|counters| metrics
  prom -->|scrape| metrics
```

| Component | Where | Role |
|---|---|---|
| `Experiment` CRD | `api/v1` | The API: spec (branch, workload, traffic, lifecycle) and status (phase, conditions) |
| Experiment reconciler | `internal/controller` | Turns each Experiment into its workload and routing, and removes them when it ends |
| Traffic router | `internal/controller/traffic_router.go`, `canary.go`, `splitter.go`, `gateway_router.go`, `external_router.go` | The data plane behind split mode, chosen once per manager. An experiment with `router: external` leaves it to a proxy of the user |
| Git webhook server | `internal/webhook` | Disables experiments when their branch is deleted or merged |
| `expo` CLI | `cmd/exp` | Lints and applies experiment files, and drives running experiments |
| `expo-experiments` chart | `charts/expo-experiments` | Renders experiment files for GitOps |
| `expo-edge-buckets` chart | `charts/expo-edge-buckets` | Optional Envoy Gateway filter that gives each user a bucket, for `splitBy: user` |
| Controller packaging | `config/` (kustomize), `dist/chart` (Helm) | Installs the CRD, RBAC and manager |

The controller is one Go binary (`cmd/main.go`) built on controller-runtime. It
runs the reconciler and, when `--git-webhook-addr` is set, the git webhook
server, in the same process. Leader election keeps one active reconciler, which
runs one worker. The git webhook server and the admission webhook run on every
replica, since their Services send requests to any of them.

## Two ways to run an experiment

An experiment file can be applied in one of two modes. The mode decides who owns
the running experiment.

```mermaid
flowchart TB
  file[Experiment file<br/>short format]
  file --> mode{mode}
  mode -- dynamic --> exp[Experiment resource<br/>experiment-dyn-NAME]
  exp --> ctrl[Expo controller<br/>owns workload and routing;<br/>live traffic dial, TTL, webhook cleanup]
  mode -- synced --> objs[Deployment or StatefulSet, Service,<br/>canary Ingress<br/>experiment-syn-NAME]
  objs --> gitowned[Git owns them;<br/>the GitOps tool syncs and prunes]
```

- **Dynamic** entries become `Experiment` resources, through `expo apply` or the
  chart. The controller owns everything that follows, so traffic can be changed
  live (`expo set-traffic`), and TTL, merge and branch-deletion cleanup apply.
- **Synced** entries are rendered by the chart straight into workloads and
  routing, with no `Experiment` resource. Git is the source of truth, and the
  controller is not involved. `expo apply` refuses synced entries.

The name in the file is a short name. The mode adds the prefix, so the same
short name becomes `experiment-dyn-NAME` or `experiment-syn-NAME`, and a file
never carries a prefix itself. See [Dual-mode
templating](helm-templating-dual-mode.md).

## The reconcile loop

The reconciler watches Experiments and the objects they own. Each pass reads the
Experiment, works out the desired state in memory, applies it, and writes the
status once at the end.

```mermaid
flowchart TD
  start([Reconcile]) --> get{Experiment<br/>exists?}
  get -- no --> gone[Undo split routing<br/>left on production routes]
  get -- being deleted --> fin[Undo split routing,<br/>then remove the finalizer]
  get -- yes --> stopped{disabled, TTL expired,<br/>branch merged or deleted?}
  stopped -- yes --> cleanup[Phase Disabled;<br/>undo routing, then delete<br/>workload, ConfigMap and Service]
  stopped -- no --> validate[Validate cluster names,<br/>target cluster, traffic mode,<br/>image policy, traffic limit,<br/>baseline selector]
  validate -- invalid --> failed[Phase Failed, SpecValid False;<br/>undo split routing]
  validate -- not this cluster --> skip[Remove what it ran here]
  validate -- valid --> legacy[Delete objects under<br/>legacy names]
  legacy --> cm[Apply ConfigMap]
  cm --> wl[Apply Deployment<br/>or StatefulSet]
  wl --> mode{traffic}
  mode -- none --> undo1[Undo split routing]
  mode -- split --> conflict{host budget<br/>exceeded?}
  conflict -- yes --> cfail[Phase Failed,<br/>HostBudgetExceeded]
  conflict -- no --> svc[Apply Service] --> podsq{a pod<br/>ready?}
  podsq -- no --> wait[Undo split routing;<br/>Pending, WorkloadNotReady]
  podsq -- yes --> route[Router: weight the host]
  undo1 & route --> running[Phase Running,<br/>Ready condition]
  running --> requeue([Requeue at TTL expiry])
```

Design choices in the loop:

- **One status write per pass.** The reconciler keeps the status in memory and
  writes it once (`persistStatus`), and only when it changed. The exception is
  disabling, which records the `Disabled` phase first so the status is final
  before the objects go.
- **Server-side apply with a skip.** Owned objects are written with server-side
  apply under the field owner `expo-controller`. The reconciler remembers the
  hash of each object it applied and the resourceVersion it got back
  (`applied_state.go`), and skips an apply when neither changed. The status is
  written once per pass, and only when it differs. A steady experiment costs no
  writes.
- **Filtered cache.** The manager caches only Deployments, StatefulSets,
  ConfigMaps, Services and Ingresses that carry the label `experiment=true`
  (`cache.go`), instead of every object of those kinds in the cluster. Baseline
  pods are read straight from the API server, metadata only where possible, so
  there is no cluster-wide Pod cache.
- **Generation-based triggers.** Experiment events trigger a pass only when the
  spec's generation changes, so the controller's own status writes do not
  retrigger it. Changes to owned objects always do.
- **A split experiment has a finalizer.** Before it writes any routing, the
  reconciler adds `expo.aleynikov.org/routing` to an enabled split experiment. A
  deletion then waits until the router's cleanup has run, so the production
  route never points at the experiment Service after garbage collection has
  deleted it. The NotFound path still undoes routing for experiments created
  before the finalizer existed.
- **Spec errors withdraw traffic, then wait; routing errors retry.** A spec
  problem found in validation (unknown cluster, missing baseline pods, an image
  outside the allowed registries, a percentage above the cap) sets `Failed` with
  a condition, undoes the experiment's split routing, and waits for the next
  change. A running experiment whose spec turns invalid, for example because its
  baseline pods are gone, thus stops taking production traffic. A failure to
  list the baseline pods is not a spec error: it is returned and retried, and
  nothing is withdrawn. A share over the host's budget sets `Failed` and waits. An error while
  applying objects or routing, including a configuration error such as
  `NoMatchingRoute`, is returned and retried with a delay that grows to one
  minute, which is also how late the end of the `ttl` of a failing or waiting
  experiment can be noticed. A configuration error also takes the split off the
  production route, so a `Failed` experiment does not keep its share. On the gateway
  backend, a change to a route for the host also triggers a pass. A host that no
  production Ingress serves (`NoMatchingIngress`, nginx backend) is looked up
  again every 30 seconds. A split that
  cannot carry traffic yet is not a failure of the experiment: it is `Pending`
  with reason `WorkloadNotReady` (no pod is ready), `ParentNotAccepted` or
  `ParentNotProgrammed`, and the workload, route and Gateway watches reconcile
  it once the missing piece is in place.
- **Leaving a cluster removes the experiment there.** When `targetClusters` no
  longer names this cluster, the reconciler removes the workload, routing,
  Service and ConfigMap, as for a disabled experiment. A failure to read the
  cluster name is returned and retried, never taken as another cluster's name,
  so an API blip does not tear down a running experiment.

### Conditions and phases

The status carries the phase and six conditions: `ControllerActive`,
`SpecValid`, `ConfigValid`, `ResourcesCreated`, `TrafficRouted` and `Ready`, each
with a reason and message. A seventh, `RestoreSkipped`, appears only when a
production route did not get back all that it had. `Ready` is true when the others are and the pods are healthy: the
rollout of the current spec is complete and the desired pods are ready. It is
checked on every pass, so it also turns false again. The controller emits an
Event when the status or reason of `TrafficRouted` changes. The [API
reference](api.md#status-conditions) lists every reason.

```mermaid
stateDiagram-v2
  [*] --> Pending: created
  Pending --> Running: a pod is ready and routing is in place
  Pending --> Failed: invalid spec or routing error
  Failed --> Running: next pass succeeds
  Running --> Failed: routing or workload error, or invalid spec
  Running --> Pending: no ready pod, or no accepting, Programmed parent
  Pending --> Disabled: enabled false, TTL, merge or branch deleted
  Running --> Disabled: enabled false, TTL, merge or branch deleted
  Failed --> Disabled: enabled false, TTL, merge or branch deleted
  Disabled --> Running: enabled again, restarted or TTL raised
  Disabled --> [*]: deleted
  Running --> [*]: deleted
```

## Objects an experiment owns

| Object | Name | When |
|---|---|---|
| ConfigMap | `NAME-config` | `config` is set; mounted at `/etc/config` |
| Deployment or StatefulSet | `NAME` | Always, from `workloadType` |
| Service | `NAME-svc` | Split mode; port 80 to the container's port |
| Service | `NAME-headless` | StatefulSet; gives its pods DNS names |
| Ingress | `NAME-canary` | Split mode on the nginx backend, unless a [splitter](#traffic-routing) serves the host |

`NAME` is the Experiment's name, which already starts with `experiment-dyn-`.
Every owned object has a controller owner reference to the Experiment, so
Kubernetes deletes them with it, and carries the labels
`app.kubernetes.io/managed-by`, `experiment: "true"` and `experiment-name:
NAME`. Earlier releases named the ConfigMap, Service and Ingress with a doubled
`experiment-` prefix; the reconciler deletes such objects when the Experiment
controls them.

The reconciler changes and deletes only objects that belong to the Experiment:
those it controls, or orphans that carry its labels. When something else already
uses one of the names, the experiment reports an error and the object stays as
it is. An object that the spec no longer needs, such as the Deployment after
`workloadType` becomes `StatefulSet`, or the ConfigMap after `config` is
removed, is deleted in the next pass.

**The main container.** `image`, `config` and the Service port apply to one
container of a copied baseline: the one that the pod's
`kubectl.kubernetes.io/default-container` annotation names, else the first.
Istio's injector sets the annotation, so an `istio-proxy` that comes first is left
alone.

**The Service port.** `NAME-svc` targets the port of the main container: the
one named `http`, else the first TCP port, else 8080.

**The workload.** With `baselineSelector`, the experiment copies the pod spec of
a running production pod, minus what Kubernetes filled in (node, priority,
injected token volume, a StatefulSet pod's hostname and subdomain), and runs
`image` in it when set. Without one it runs a single container with `image`, or
an image derived from the branch. The baseline's labels are not copied, so
production Services never select the experiment's pods.

## Traffic routing

| Mode | Experiment pods get | How |
|---|---|---|
| `none` | No user traffic | Nothing is routed; reach the pods directly for testing |
| `split` | `trafficPercent` of a host's requests, plus requests matching `match` | The traffic router |

### The traffic router

Split mode depends on the cluster's data plane, but the experiment file does
not. The reconciler creates the experiment Service itself, because every backend
routes to it, and hands the weighting to a `TrafficRouter`:

```go
type TrafficRouter interface {
    Name() string
    ReconcileSplit(ctx context.Context, exp *Experiment) error
    CleanupSplit(ctx context.Context, exp *Experiment) error
}
```

The operator picks the router for the whole manager with `--traffic-backend`
(`nginx`, `gateway` or `auto`), resolved once at startup. The backend is a fact
about the cluster, not about the experiment, so it is not an Experiment field:
the same file runs on any cluster. The resolved backend is logged and named in
each split experiment's `TrafficRouted` message, and `status.traffic` records
it.

**A split waits until it can carry traffic.** Both routers write the split only
when at least one pod of the experiment is ready, since a Service with no ready
pod answers every request with an error. Until then, and again whenever every
pod stops being ready, the router removes its split, and the experiment is
`Pending` with reason `WorkloadNotReady`; the workload watch reconciles it when
a pod becomes ready. Pods of an earlier revision count, so a new image that
crashes keeps the split on the pods that still run.

**Parent Gateway acceptance.** An HTTPRoute lists one or more Gateways in
`parentRefs`. The Gateway controller (e.g., Envoy Gateway) becomes a "parent" by
processing the route and writing its decision to `status.parents[*].conditions`,
marking it `Accepted: True` or `Accepted: False`. The gateway router writes the
weights only when a parent accepted the route, that parent Gateway is
`Programmed`, and the listener the route names, when it names one, is
`Programmed` too. A Gateway object that cannot be found is not `Programmed`, so
the experiment waits; the same holds when the cluster does not serve the Gateway
kind. While any of this is missing, the experiment stays `Pending` with reason
`ParentNotAccepted` or `ParentNotProgrammed`, the route keeps its platform
rules, and a route problem is reported before `WorkloadNotReady`. The HTTPRoute
watch and a Gateway watch trigger a new pass when either changes.

```mermaid
flowchart LR
  exp[Split experiment<br/>host, trafficPercent, match]
  exp --> svc[Experiment Service<br/>NAME-svc]
  exp --> r{--traffic-backend}
  r -- nginx --> ing[Canary Ingress NAME-canary<br/>canary-weight, by-header, by-cookie]
  ing -. ingress-nginx merges with .-> prodIng[Production Ingress<br/>for host]
  r -- gateway --> hr[Production HTTPRoute for host<br/>experiment added as a weighted backend]
  ing --> svc
  hr --> svc
```

**nginx.** A canary Ingress for the host whose only backend is the experiment
Service. ingress-nginx merges it with the production Ingress for the same host
and applies the weight and the header and cookie rules. It merges path by path
and within one ingress class, so the canary copies the class and the paths of
the production Ingresses for the host in its namespace, or, when its namespace
has none, of those in any namespace. When no production Ingress serves the host,
ingress-nginx ignores the canary, so the experiment is `Failed` with reason
`NoMatchingIngress`; the canary still exists, for `/` and without a class, and
the split starts once such an Ingress appears. Production Ingresses are not watched, because the
manager's cache holds only Expo's own objects. Instead, a split experiment on
this backend is reconciled at least every 30 seconds, so the canary follows a
change to a production Ingress within that time.

ingress-nginx sends canary traffic to only one canary Ingress per host, and its
admission webhook rejects a second one. So when several experiments share a
host, the controller puts a **splitter** between them:

```mermaid
flowchart LR
  c([Requests for the host]) --> n{ingress-nginx}
  n -- 85% --> p[Production]
  n -- "15%, canary-weight" --> s[Splitter<br/>expo-split-HASH]
  s -- 5 of 15 --> a[Experiment A Service<br/>trafficPercent 5]
  s -- 10 of 15 --> b[Experiment B Service<br/>trafficPercent 10]
```

- The splitter is an nginx Deployment with two replicas, a Service, a ConfigMap
  and a canary Ingress in the experiments' namespace. All are named
  `expo-split-` and a hash of the host, and are labelled
  `expo.aleynikov.org/split-host`. The canary weight is the sum of the shares.
  Its image is `nginx:stable-alpine`, which the cluster must be able to pull.
- It exists only while two or more experiments on the host get requests. One
  experiment alone keeps the direct `NAME-canary` Ingress, and gets it back when
  the others leave. The change from one canary to the other leaves a moment in
  which production serves every request.
- While no pod of the splitter is ready, one experiment is routed directly: one
  that already has traffic, else the oldest. The others are `Pending` with
  reason `SplitterNotReady`, and join when a pod is ready.
- A new split rolls the splitter's pods. The old ones divide what they get among
  the experiments they know, so until they are gone the canary weight can fall
  but not rise, and an experiment that joins is `Pending` with the same reason.
- A canary Ingress holds one header and cookie rule, so one experiment per
  shared host can set `match`. The splitter checks the rule again and sends the
  requests it selects to that experiment. A second experiment with `match` is
  `Failed` with reason `TrafficConfigError`.
- No experiment owns these objects, since several share them. Their
  `expo.aleynikov.org/split-members` annotation lists the experiments, and the
  controller deletes them when the last one leaves.

**gateway.** Gateway API has no canary merge, and it gives a tie between two
routes for the same host and path to the older route. A separate experiment
route would receive nothing. So the gateway router edits the production
`HTTPRoute` that serves the host:

```mermaid
flowchart LR
  subgraph before[Before]
    b1[rule: PathPrefix /<br/>prod weight 1]
  end
  subgraph after[With trafficPercent 10 and a header match]
    a1[rule: PathPrefix /<br/>prod weight 90<br/>NAME-svc weight 10]
    a2[rule expo-NAME-0:<br/>PathPrefix / and the header<br/>NAME-svc]
  end
  before -- ReconcileSplit --> after
  after -- CleanupSplit --> before
```

- In every rule with backends, each production weight `w` becomes `w × (100 −
  p)` and the experiment Service is added at `p × W`, where `W` is the rule's
  total. The experiment gets `p`% of each rule and production keeps its ratios.
- Several experiments on one host each add their own backend at their own `p ×
  W`, and production weights become `w × (100 − S)`, where `S` is the sum of the
  percentages. With experiments at 5 and 10, a rule with one production backend
  of weight 1 gets the weights 85, 5 and 10. When one leaves, the others keep
  their weights and production gets its part back. A request that the `match` of
  two experiments selects goes to the one whose name sorts first.
- `match` adds a rule named `expo-NAME-n` that copies the matches of the weighted
  rules and adds the header (or a `Cookie` regular expression), so Gateway API
  prefers it for matching requests. Rules with the same filters and timeouts share
  one copy, because a route holds 16 rules.
- `selectByHeader` adds such a rule for the header `x-expo-experiment`, and one per
  production rule for the value `production`. `splitBy: user` adds one for the
  buckets in `status.buckets`, and no weight.
- Copies of one rule tie, and the first in the route wins, so they stand in the
  order names, `match`, buckets. They follow the platform's rules.
- The original weights go into the route's `expo.aleynikov.org/split`
  annotation, with a hash of each rule's matches and the percentage, match, group
  and buckets of each experiment. An annotation that an earlier release wrote is still
  read; another experiment can join once the one it names has been reconciled,
  which happens when the new release starts. `CleanupSplit` removes the
  experiment's backends and rules and restores those weights. It finds each rule
  by its hash, so rules that someone adds, removes or reorders meanwhile do not
  shift the weights onto another rule. For a rule whose matches changed, it
  computes the original weights back from the scaled ones.
- Every pass undoes the experiment's change and applies the current spec, so a
  new weight replaces the old one and an unchanged spec writes nothing. Writes
  use the route's resourceVersion and retry on conflict. While the split cannot
  carry traffic (no accepting, `Programmed` parent, or no ready pod), a pass
  removes the experiment's earlier weights and writes nothing else.
- The controller never creates or deletes a route. It watches `HTTPRoute`s and
  `Gateway`s only on the gateway backend, so clusters without Gateway API never
  watch the types.

**Tag propagation.** With `experimentGroup`, the gateway router also serves the
group's other services. The edge route, marked `expo.aleynikov.org/tag-role:
edge`, decides membership and sets the tag. The `internal` route, marked
`tag-role: internal`, gets one rule per production rule that matches the
promoted header and sends tagged requests to the experiment. Requests without
the tag go to production. The platform writes a strip of inbound tags on every
edge rule, and the controller checks it. While the experiment runs, the
controller moves the strip of each weighted rule onto the production backends,
so the strip and the tag act at the same level; cleanup puts it back. The [tag
propagation guide](tag-propagation.md) covers the details.

```mermaid
flowchart LR
  c([Client]) --> e[Edge HTTPRoute<br/>tag-role: edge<br/>strip, then select and tag]
  e -- tagged --> x[Experiment Service]
  e -- untagged --> p[Production]
  s[Sibling service] -- baggage forwarded --> i[Internal HTTPRoute<br/>tag-role: internal]
  i -- x-expo-group matches --> x2[Experiment Service of the group]
  i -- no tag --> p2[Production]
```

**Shared hosts within a budget.** Several split experiments in one namespace may
name the same host, each with its own `trafficPercent`. Their shares on one host
together may not exceed the host's budget, a limit on the harm that a bad version
can do. It holds for an experiment that is alone on its host too. The budget is
20%, unless the manager's `--default-host-traffic-percent` sets another default,
from 0 to 50. Only the operator of the application can allow another limit for
it, up to 100, with the annotation `expo.aleynikov.org/max-traffic-percent` on
its production Ingress or `HTTPRoute`; a field or annotation of the Experiment
has no such effect. See
[Traffic budget of a host](api.md#traffic-budget-of-a-host). The reconciler
refuses an experiment whose share would take the host over that budget. The
refused one does not start routing, and loses the split it had. A peer counts when it is running, has no spec error and targets this
cluster, and it either routes now or is older than the experiment being checked.
An experiment refused by the budget counts for nothing, so it never takes budget
from one that routes. When a peer is disabled, deleted, moved to another host or
found to have a spec error, the refused experiment is reconciled and takes the
freed share. An experiment that targets only other clusters adds nothing to this
cluster's budget. An experiment that waits for the splitter counts, because it
has its share as soon as the splitter is ready. A share that an experiment asks
for in a new spec counts once its own pass has accepted it; until then the share
in effect counts. The check compares Experiments, read from the API server,
before any router runs, so the rule is the same on every backend. Synced-mode
experiments have no Experiment object and are not counted. The comparison is safe
because the controller runs one worker (`MaxConcurrentReconciles: 1`), so two
experiments are never reconciled at once; raising it would need a lock or an
index on the host.

**Switching backends.** Each router undoes only its own routing, so when the
manager starts it runs a sweep, as the leader, of what the other backend left:
under `gateway` it deletes the canary Ingresses that Experiments control and the
splitters of shared hosts; under
`nginx` it reads HTTPRoutes straight from the API server, once, and undoes every
experiment's weights, match rules and tag rules on them. A cluster without the
HTTPRoute kind has nothing to sweep. The sweep retries until it succeeds.

**External routers.** An experiment with `router: external` uses none of the backends. The
reconciler picks the router for each experiment, and for this one `external_router.go`
writes the host and the share on the experiment Service, in the same apply as the
Service itself, so a wrong share is never visible. A proxy of the user reads them there.
Cleanup withdraws the share and also removes the routing of the backend, because the spec
may have changed since the routing was written. The time at which the share fell to 0 is
on the Service, so the wait before the pods go survives a restart of the controller. The
nginx splitter and the gateway weights leave these experiments out, and a host with both
kinds of router is refused with `RouterConflict`. See
[Let your own proxy divide the traffic](howto-external-router.md).

**Fields one backend cannot honor.** A split field that only one backend
supports is listed in `api/v1.BackendSpecificFields`. The reconciler, the
admission validator and `expo lint --traffic-backend` reject it on the other
backend, instead of silently ignoring it. The list holds `experimentGroup`,
`selectByHeader` and `splitBy: user`, which only the gateway backend honors, and `match`,
which both honor. An external router honors none of them.

## Experiment lifecycle

```mermaid
sequenceDiagram
  autonumber
  participant Dev as Developer
  participant Git as Git provider
  participant Hook as Git webhook server
  participant API as API server
  participant Rec as Reconciler
  participant DP as Data plane

  Dev->>API: expo apply (Experiment, split 5%)
  API-->>Rec: Experiment created
  Rec->>API: ConfigMap, Deployment, Service
  Rec->>DP: Canary Ingress, or weights on HTTPRoute
  Rec->>API: status Running, Ready once the pods are
  Dev->>API: expo set-traffic --percent 15
  API-->>Rec: spec changed
  Rec->>DP: weight 15
  Git->>Hook: pull request merged (signed)
  Hook->>API: status.autoDisabled (disableOnMerge)
  API-->>Rec: status changed
  Rec->>DP: remove canary, or restore HTTPRoute
  Rec->>API: delete workload, Service, ConfigMap
  Rec->>API: status Disabled
```

An experiment ends in one of these ways, and every one of them goes through the
same cleanup. With `router: external`, the pods and the Service stay for the drain time
first:

| Trigger | What sets it |
|---|---|
| `enabled: false` | `expo disable`, a patch, or GitOps |
| TTL expiry | The reconciler, which requeues itself for the expiry time |
| Branch deleted | The git webhook server, on a push or delete event that deletes the branch |
| Pull request merged | The git webhook server, when `disableOnMerge` is set; a pull request closed without merging does not count |
| Experiment deleted | A split experiment's finalizer holds the deletion until the reconciler has undone its routing, including any change to a production `HTTPRoute`, which the experiment does not own; Kubernetes then deletes the owned objects through owner references |
| Cluster dropped from `targetClusters` | The controller of that cluster removes the workload, routing, Service and ConfigMap there; the Experiment stays |

**Why an automatic stop does not write the spec.** The spec belongs to whoever
applies it. If Expo set `enabled: false`, the next `expo apply`, Helm upgrade or
GitOps sync would set it back to `true` and restart the experiment, and a tool
with self-heal would undo Expo's write within seconds, again and again. So a git
event is recorded in `status.autoDisabled`, which those tools do not write, and
the end of the TTL is computed from the creation time and `ttl` on each pass.
`expo enable` restarts an experiment by setting the annotation
`expo.aleynikov.org/restarted-at`, which outranks an earlier event: users may not
write the status, and tools leave annotations they do not know alone. The cost is
that `spec.enabled` alone does not tell whether an experiment runs; `status.phase`
does.

**The git webhook server.** It listens on `--git-webhook-addr` with one path per
provider (`/webhook/github`, `/webhook/gitlab`, `/webhook/gitea`). Each request
is authenticated with the provider's signature or token, using a secret from an
environment variable that comes from a Kubernetes Secret. A signature covers the
body, so the body is read before it is authenticated. One body is capped at
25 MiB and all of them together at 96 MiB, and a request must arrive within 30
seconds, so clients without the secret cannot exhaust the manager's memory.
Above the total, a request gets 503. Each provider's own payload
is decoded into one push or pull request event. An event reaches the experiments
of its branch, narrowed to one repository by `repository` and to one provider by
`gitProvider` when those are set, so a branch of the same name in another
repository does not disable them. For the same reason the merge of a pull request
from a fork disables nothing: its branch is the fork's. It only ever disables experiments; it never
creates one.

## Multi-cluster targeting

One experiment file can be applied to several clusters. `targetClusters` lists
the clusters that should run it, and each controller compares the list with its
own name, from the `CLUSTER_NAME` environment variable or the `cluster-name` key
of the `expo-system/cluster-info` ConfigMap. A controller outside the list skips
the experiment, and removes what it ran there if the list used to name its
cluster. A failure to read the ConfigMap is retried; only a missing ConfigMap or
key gives the default name. With `--valid-cluster-names`, a name outside the
configured set is a spec error, so a typo does not silently match no cluster.

## Validation layers

Each layer catches what it can see, as early as possible.

| Layer | Runs | Catches |
|---|---|---|
| `expo lint` | Before commit or in CI | Unknown keys, name prefixes and length, mode, required fields, positive durations, split without host; warnings for settings that have no effect |
| `expo apply` | Before the write | Unknown keys, `apiVersion` or `kind` in the file, missing branch, name prefixes, mode, `clusters` with `targetClusters`; refuses synced entries |
| Chart render | `helm template`, GitOps sync | Name prefixes, mode, traffic mode, split without host |
| CRD schema | API server | Types, enums, ranges |
| Admission | API server, when installed | The spec checks, name length and TTL, plus the cluster's image registries and traffic cap |
| Reconciler | Every pass | Name length, TTL, cluster names and targeting, image registries, traffic cap, baseline pods present, the traffic budget of the host, one `splitBy` and one kind of router per host, fields the backend cannot honor, routing limits |

The admission validator (`internal/webhook/admission.go`) runs the same spec
checks at admission time. The manager serves it at `/validate-experiment` on the
webhook port, but only when a serving certificate is mounted. The
`ValidatingWebhookConfiguration` is opt-in: `kubectl apply -k config/webhook`
installs it with cert-manager. It is not part of `config/default`. Until it is
applied, the reconciler's checks are the only cluster-side defense.

Admission checks a create in full, and an update only when it could make a valid
experiment invalid. An update passes unchecked when the experiment is being
deleted, when its spec is unchanged, as with a finalizer or label change, or
when the only change disables it. The policy comes from manager flags, which can
tighten after an experiment is stored. Checking every update in full would then
refuse the controller's removal of its finalizer, so the experiment could never
be deleted, and refuse the `expo disable` write that turns it off. The reconciler reports such an experiment as a spec error and takes it
out of traffic.

## Observability

The manager serves its metrics on the endpoint that the `ServiceMonitor`
scrapes. The `expo_` series come in two kinds. Fleet state (which Experiments
exist, their phase, conditions, split percentage and pod counts) is read from
the manager cache when Prometheus scrapes, so a scrape makes no API-server
request and a deleted Experiment leaves no series. Lifecycle and webhook
counters (auto-disables, git webhook results, admission reviews) increase at the
action they count. The controller-runtime and client-go metrics for reconcile,
workqueue and API-call health are exported as well. See [Metrics](metrics.md)
for each series, its labels and example queries.

## Deployment

```mermaid
flowchart LR
  subgraph install[Install paths]
    kz[kustomize<br/>config/default]
    helm[Helm<br/>dist/chart]
  end
  kz & helm --> ns[expo-system namespace]
  ns --> mgr[Deployment expo-controller-manager<br/>leader election, health probes,<br/>metrics over HTTPS]
  ns --> rbac[ClusterRole manager-role<br/>Experiments, workloads, Services,<br/>Ingresses, HTTPRoutes, Gateways, Events]
  kz & helm --> crd[CRD experiments.expo.aleynikov.org]
```

Both install paths deploy the same manager, RBAC and CRD; see
[Kustomize and Helm](#kustomize-and-helm) for how they relate. The manager
needs RBAC for the objects it owns, `update` on `experiments/finalizers`, and,
for the gateway backend, `get`, `list`, `watch`, `update` and `patch` on
`httproutes`, but not `create` or `delete`, and `get`, `list` and `watch` on
`gateways`. It also needs `create` and `patch` on `events.k8s.io` events. When
metrics are enabled, it serves them over HTTPS with authentication, including
the `expo_` series described in [Observability](#observability).

Split experiments carry a finalizer that only the controller removes, so delete
or disable them before uninstalling it; otherwise their deletion waits. See
[Deployment](deployment.md).

### Kustomize and Helm

Kustomize and Helm are alternatives for the same job: turning base Kubernetes
YAML into the manifests a cluster applies. Kustomize overlays patches on plain
YAML with no templating language; Helm renders Go templates against a
`values.yaml` and packages the result as a versioned, redistributable chart. A
project usually picks one. Expo uses both, for four artifacts that do not
overlap:

| Artifact | Tool | Purpose |
|---|---|---|
| `config/` | kustomize | Source of truth for the controller's manifests, the kubebuilder scaffold that `make install`, `make deploy` and `make build-installer` operate on. For contributors running against a dev cluster, not for end users. |
| `dist/chart`, `dist/install.yaml` | Helm, flat YAML | The controller packaged for end users. Both come from the `config/` kustomize output: `make build-installer` generates the flat `install.yaml`, and the kubebuilder Helm plugin scaffolded the chart, which is maintained by hand since. |
| `charts/expo-experiments` | Helm | For users to author their own `Experiment` resources, not to install the controller. Helm fits that GitOps flow: many experiments from one `values.yaml`, synced by a tool such as Argo CD, as in [Dual-mode templating](helm-templating-dual-mode.md). |
| `charts/expo-edge-buckets` | Helm | An optional Envoy Gateway policy that users install next to their routes. See [Keep users on one side of a split](howto-pin-users.md). |

So kustomize is the authoring form for the controller, and Helm serves the
jobs kustomize does not: a packaged controller install for the Helm ecosystem,
a templating front end for users' experiment files, and the optional edge filter. The controller's Helm
chart was scaffolded from the kustomize tree by the kubebuilder Helm plugin, but
`make build-installer` does not regenerate it. A change to `config/` must be
carried over to `dist/chart`, by hand or by running the plugin again.

`make deploy` runs `kustomize edit set image`, which rewrites the tracked
`config/manager/kustomization.yaml` in place: `config/` is both the authoring
source and a mutable build input, a known rough edge of the kubebuilder
kustomize setup rather than of Helm.

## Repository map

| Path | Contents |
|---|---|
| `api/v1` | `Experiment` types, constants, shared validation helpers |
| `internal/controller` | Reconciler, traffic routers, cache options, baseline handling |
| `internal/webhook` | Git webhook server, event handlers, admission validator |
| `cmd/main.go` | Manager entry point and flags |
| `cmd/exp` | `expo` CLI |
| `charts/expo-experiments` | Chart that renders experiment files |
| `charts/expo-edge-buckets` | Optional chart with the Envoy Gateway filter for `splitBy: user` |
| `dist/chart` | Chart that installs the controller |
| `config/` | Kustomize configuration: CRD, RBAC, manager, samples |
| `test/edgebuckets` | Unit tests of that filter |
| `test/e2e` | End-to-end specs that run on a k3d cluster, on either traffic backend |
| `openspec/` | Specifications and change proposals |

## Design decisions

Each entry gives the choice, the reason, and what it costs.

**One traffic router per cluster, selected at startup.** `--traffic-backend` is
resolved once, and `auto` uses discovery. The data plane is a property of the
cluster, so every Experiment in it uses the same one. Choosing per Experiment
would let one file mean different things on different clusters, the same
divergence the field guard exists to prevent. The cost is a restart to change
backends, and a short gap in each split while the startup sweep removes the old
backend's routing and the new backend writes its own.

**The gateway router edits the production HTTPRoute.** A separate experiment
route would receive no traffic. Gateway API breaks ties between equal routes in
favour of the older one, and the production route is older. Editing its weights
and rules makes the split work with any conforming implementation. The cost is
that Expo now writes to an object it does not own, so it keeps a record of the
original state (the `expo.aleynikov.org/split` annotation) and restores it when
the experiment ends. A GitOps tool that reverts the route has to
ignore those fields.

**The restore goes by the rule, not by its position.** The record has a hash of
each rule's matches, so a rule that another controller inserts, removes or moves
does not shift weights onto the wrong rule. A rule that no longer has the
experiment's backend was rewritten by someone else, and keeps what they wrote. What
could not be put back is reported in the condition `RestoreSkipped` and in an Event.
[What happens to the route when an experiment ends](howto-gateway-backend.md#what-happens-to-the-route-when-an-experiment-ends)
has every case.

**A deleted Experiment restores the route before it goes.** The production route
is not owned, so Kubernetes garbage collection cannot clean it up, and it would
delete the experiment Service while the route still sends it traffic. A split
experiment therefore carries a finalizer, and the reconciler runs the router's
cleanup before it removes it. The cost is that deleting a split experiment needs
a running controller. For an experiment without the finalizer, the reconciler
runs the cleanup when it gets the NotFound, with the name and namespace it still
has.

**A split needs a ready pod.** Writing the weights while the experiment has no
ready pod would send that share of production requests to a Service that answers
each with an error, while the status already showed the problem. The routers
wait for one ready pod and remove the split when none is. The cost is that a
split appears a little later than the workload.

**A spec error withdraws traffic.** The status of a running experiment whose
spec turns invalid says `Failed`, and the traffic follows the status: its split
is undone. Its workload keeps running without traffic, so a typo does not throw
away pods someone may be inspecting.

**Creating an Experiment is a production deploy.** An Experiment can run any
image, copy a production pod with its service account, environment and Secrets,
and take a share of a host's requests. Access to `experiments` is granted on that basis. A baseline pod that mounts a writable
persistent volume claim is refused, unless the manager runs with
`--allow-baseline-claims`: the copy would write to production's data. Three more
flags narrow it: `--allowed-image-registries`, `--max-traffic-percent` and
`--drop-baseline-service-account`. The reconciler enforces the first two as spec
errors, and admission refuses them when it is installed. The budget of each host
also limits `split` experiments, by 20% unless an operator allows more. See
[Deployment](deployment.md#4-who-may-create-experiments).

**Owned objects are named from the Experiment.** `<name>-config`, `-svc` and
`-canary` cannot collide across experiments, because the names already start
with `experiment-dyn-`. An object of the same name that belongs to something
else is never changed or deleted. Earlier releases doubled that prefix, so the
reconciler deletes objects under the old names when it adopts an Experiment.

**Unsupported fields are rejected, not ignored.** A field that one backend does
not honour is an error on that backend: `expo lint` reports it, admission
refuses it (when enabled), and the reconciler does not write anything. Silently
ignoring it would make the same file behave differently on each cluster. The
cost is that a new backend-specific field must be listed in
`BackendSpecificFields` to be checked.

**Admission is opt-in and requires a certificate.** Admission validation catches
invalid Experiments before they are stored, but it adds a dependency on
cert-manager, and with `failurePolicy: Fail` a stopped webhook blocks every
Experiment write. Default installs therefore leave it out. The server only
starts when a serving certificate is mounted, because without one it cannot
start, and that would stop the manager.

**The experiment image repository is a flag.** Experiments that set no
`spec.image` run the project image for their branch. The repository is a flag
(`--experiment-image-repository`) with the previous value as its default, so
other registries need no code change.

## Known limitations

- **Stickiness needs the gateway backend.** By default each request is chosen
  independently. `splitBy: user` keeps a user on one side; it needs the gateway
  backend and an edge that sets a bucket. The nginx backend can only pin known
  clients, with `match`. See [Keep users on one side of a split](howto-pin-users.md).
- **Edge only, unless grouped.** The split weights requests entering through
  `host`. Calls between services are weighted only when the experiments share an
  `experimentGroup`, which needs the gateway backend and the edge and internal
  routes. See [tag propagation](tag-propagation.md).
- **A percentage inside a match** (for example 5% of requests with a header) is
  not supported on either backend.
- **Admission validation is opt-in.** It needs cert-manager and
  `config/webhook`, as described under [Validation layers](#validation-layers).
  Its failure policy is `Fail`, so while the webhook is down, Experiments cannot
  be created or updated.
- **GitOps and the gateway backend.** A GitOps tool that manages the production
  `HTTPRoute` must ignore its rules, or it reverts the experiment's weights. See
  [Traffic backends](api.md#traffic-backends).
- **The data plane is trusted.** `TrafficRouted=True` means that a pod is ready
  and that the Gateway reports the route accepted and `Programmed`. Expo does
  not send requests to check that the split reaches the pods.
- **An external router is not checked at all.** With `router: external`, Expo shows the
  share that it published, and cannot see what the proxy does with it.
- **Deletion needs the controller.** A split experiment's finalizer is removed
  only by the controller. With the controller gone, remove it by hand after
  restoring the route.
- **The traffic cap counts the percentage only.** Requests that match `match`,
  or name the experiment with `selectByHeader`, reach it whatever the cap.
- **No grace period for a missing baseline.** When a check finds no pod that
  matches `baselineSelector`, the experiment is withdrawn at once, even if the
  pods are only being replaced. It is routed again within 30 seconds of the
  pods' return.
- **The name prefix is not enforced.** The controller accepts an Experiment
  whose name does not start with `experiment-dyn-`, so that existing ones keep
  working. Its objects can then have the same names as other objects in the
  namespace. Expo leaves those alone, and the experiment reports an error.
- **A git event that never arrives is lost.** Expo learns of a merge or a deleted
  branch only from the webhook. It does not ask the Git provider afterwards, so
  an event sent while no manager replica runs, or before the experiment exists,
  never stops the experiment. Set a `ttl` on every experiment as the backstop.
- **A failed webhook disable is not queued.** The git webhook server retries a
  disable for a few seconds, then answers the delivery with 500. Someone may
  have to send it again from the Git provider. Set a `ttl`, so the experiment
  ends even when nobody does.
