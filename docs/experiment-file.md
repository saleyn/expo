# Experiment File Reference

One YAML file describes one or more experiments. The same keys work in three
places:

- `expo apply -f <file>` creates or updates dynamic Experiment resources.
- `expo lint <file>` checks a file before it is applied or merged.
- `helm template charts/expo-experiments -f <file>` renders synced entries as
  Kubernetes objects and dynamic entries as Experiment resources.

## File Shapes

A file takes one of two shapes.

**One experiment.** The keys sit at the top level.

```yaml
branch: feature/checkout-v2
traffic: split
trafficPercent: 5
host: api.example.com
ttl: 7d
```

**Several experiments.** A top-level `experiments` list holds them, and an
optional `globals` block sets defaults for every entry.

```yaml
globals:
  mode: dynamic
  namespace: staging

experiments:
  - name: payment-retry
    branch: feature/payment-retry
    traffic: split
    trafficPercent: 5
    host: payments.example.com
    clusters: [staging-eu]
    ttl: 7d
  - name: payment-idempotency
    branch: feature/payment-idempotency
    ttl: 7d
```

A file may hold only `globals` and `experiments`. Any other top-level key is an
error, and so is `apiVersion` or `kind`: expo fills those in.

Unknown keys are errors in `expo apply` and `expo lint`, so a misspelled key
fails instead of being ignored. The chart ignores unknown keys, so lint a file
before Argo CD or Helm renders it.

## Globals

A `globals` block sets defaults for every experiment in the file. It can hold any
Experiment spec key, plus `mode` and `namespace`. It cannot hold `name` or
`branch`, because those identify one experiment.

Defaults come from three layers, lowest first:

1. `config/globals.yaml`, a shared file for the whole repository.
2. The `globals` block of the experiment file.
3. The entry's own keys, in a list file, or the top-level keys of a
   one-experiment file.

A key in a higher layer replaces the same key from a lower layer. Maps such as
`config` and `baselineSelector` are replaced as a whole, not merged key by key.

```yaml
# config/globals.yaml
globals:
  workloadType: Deployment
  replicas: 1
  config:
    LOG_LEVEL: info
  registry: ghcr.io/saleyn/expo   # chart only
  defaultReplicas: 1                                    # chart only
  containerPort: 8080                                   # chart only
```

`expo apply` and `expo lint` look for `config/globals.yaml` by walking up from
the experiment file's directory and use the nearest one. Pass `--globals <path>`
to use another file. Helm cannot search directories, so pass the file with
`-f` before the experiment file:

```bash
helm template expo charts/expo-experiments -f config/globals.yaml -f experiments/checkout.yaml
```

The chart-only keys (`registry`, `defaultReplicas`, `containerPort`,
`ingressClassName`, `ingressPaths`) are read by the chart only. `expo apply` and `expo lint` ignore them, so one shared file
works with all three tools. A misspelled key is still an error in `expo apply`.

## Top-Level Keys

These keys belong to the file, not to the Experiment spec.

| Key | Type | Default | Applies to | Description |
|---|---|---|---|---|
| `name` | string | derived from `branch` | both modes | Short name without a prefix. expo adds `experiment-dyn-` or `experiment-syn-` from `mode`. |
| `namespace` | string | `-n` flag, else `default` | both modes | Namespace for the experiment. A list file can set it in `globals`. |
| `mode` | `dynamic` or `synced` | `dynamic` | both modes | Chooses the prefix and the renderer. `expo apply` accepts only `dynamic`. A list file can set it in `globals`. |
| `clusters` | list of strings | none | dynamic (and synced in the chart) | Short name for `spec.targetClusters`. Do not set it together with `targetClusters`. |

### Name Derivation

When `name` is missing, the short name comes from `branch`: the `feature/`
prefix is removed, letters become lowercase, and each run of characters other
than letters, digits and `-` becomes one `-`.

| `branch` | Short name | Dynamic resource | Synced objects |
|---|---|---|---|
| `feature/checkout-v2` | `checkout-v2` | `experiment-dyn-checkout-v2` | `experiment-syn-checkout-v2` |
| `bugfix/auth-token-leak` | `bugfix-auth-token-leak` | `experiment-dyn-bugfix-auth-token-leak` | `experiment-syn-bugfix-auth-token-leak` |
| `feature/JIRA-12_fix` | `jira-12-fix` | `experiment-dyn-jira-12-fix` | `experiment-syn-jira-12-fix` |

Two branches can give the same name, such as `fix_a` and `fix/a`. Set `name` for
one of them then.

A `name` that already starts with `experiment-dyn-` or `experiment-syn-` is an
error. Write `checkout-beta`, not `experiment-dyn-checkout-beta`. A `name` with
characters other than lowercase letters, digits and `-` is an error too, because
Kubernetes refuses it.

## Experiment Spec Keys

Every key below is a field of the Experiment spec. In one-experiment files they
sit at the top level, and in list files they sit under each entry. Key names
match the CRD exactly.

| Key | Type | Default | Required | Rules |
|---|---|---|---|---|
| `branch` | string | none | yes | Non-empty. Source of the default name and image. |
| `workloadType` | `Deployment` or `StatefulSet` | `Deployment` | no | `expo apply` sets the default. |
| `image` | string | see [Image](#image) | no | Full image reference. |
| `replicas` | integer, 0 or more | `1` | no | Number of pods. |
| `traffic` | `none` or `split` | `none` | no | See [Traffic Modes](#traffic-modes). |
| `trafficPercent` | integer, 0 to 100 | `1` in split mode | no | Canary weight for split mode, within the [traffic budget of the host](api.md#traffic-budget-of-a-host), 20% by default. Other modes ignore it. |
| `host` | string | none | required for `split` | Hostname that split mode weights. The production Ingress or `HTTPRoute` must serve it. |
| `baselineSelector` | map of label to value | none | no | Labels that select the production pods whose pod template the experiment copies. |
| `match` | object | none | no | Header or cookie rule, split mode only. See [Match Rules](#match-rules). |
| `splitBy` | `request` or `user` | `request` | no | Split mode; `user` needs the gateway backend and dynamic mode. With `user`, `trafficPercent` is a share of the users, who each stay on one side. See [Keep users on one side of a split](howto-pin-users.md). |
| `router` | `external` | unset | no | Dynamic mode and split mode only. A proxy that Expo does not configure divides the traffic of `host`. Unset means the traffic backend of the cluster. See [Let your own proxy divide the traffic](howto-external-router.md). |
| `selectByHeader` | boolean | `false` | no | Gateway backend, dynamic mode and split mode only. Requests can choose the experiment with the header `x-expo-experiment: <name>`. `globals` cannot set it. |
| `experimentGroup` | string, kebab-case, up to 63 characters | none | no | Gateway backend and split mode only. Experiments in one group share a membership tag across services. See [tag propagation](tag-propagation.md). |
| `config` | map of string to string | none | no | Settings for the experiment. Dynamic mode mounts them as files under `/etc/config`; synced mode sets them as environment variables. See [Experiment Configuration](config-overrides.md). |
| `enabled` | boolean | `true` | no | `false` disables the experiment without deleting it. `true` does not restart one whose TTL ended or whose branch was merged or deleted; see [the API reference](api.md#cleanup). |
| `ttl` | duration string | none (no expiry) | no | Dynamic mode only. A positive duration such as `7d`, `48h` or `1h30m`; see [the API reference](api.md#lifecycle-management) for the accepted syntax. |
| `disableOnMerge` | boolean | unset | no | When `true`, the git webhook server disables the experiment when a merge event arrives for its branch. See [Webhook Setup](webhook-setup.md). |
| `gitProvider` | `github`, `gitlab` or `gitea` | unset | no | When set, the git webhook server applies only events from that provider. |
| `repository` | string | unset | no | When set, the git webhook server applies only events from this repository, given as `owner/name` or a URL. See [Webhook Setup](webhook-setup.md#which-experiments-an-event-reaches). |
| `gitWebhookSecret` | string | unset | no | Informational. The controller does not read it: the git webhook server checks signatures with one secret per provider, set on the manager. Never put a secret value here. |
| `targetClusters` | list of strings | none | no | Full name for `clusters`. |

### Traffic Modes

- **`none`**: the experiment runs in isolation. No user traffic reaches it.
- **`split`**: the traffic backend, a canary Ingress or the production
  `HTTPRoute`, sends `trafficPercent` of requests for `host` to the experiment.
  `match` can route matching requests to it instead. With `experimentGroup`, the
  membership is carried on to the group's other services; see
  [tag propagation](tag-propagation.md).

With `splitBy: user`, `trafficPercent` is a share of the users instead of the
requests, and `selectByHeader` lets a request choose the experiment by name. See
[Keep users on one side of a split](howto-pin-users.md).

With `router: external`, a proxy of your own sends the share instead of the traffic
backend, and Expo publishes the share for it. See
[Let your own proxy divide the traffic](howto-external-router.md).

`trafficPercent` applies only to split mode, and `match` applies only to split
mode too. Lint warns when `match` is set outside split mode.

### Match Rules

`match` routes requests by header or cookie. It has one or both of these keys:

```yaml
match:
  header:
    name: X-Experiment      # letters, digits and - only; up to 128 characters
    value: checkout-v2      # required; up to 256 characters
  cookie: experiment        # letters, digits, _, . and -; up to 64 characters
```

- A header or cookie rule is checked before `trafficPercent`. A matched request
  always goes to the experiment, regardless of `trafficPercent`.
- Only one header rule is allowed.
- On the nginx backend, one of the experiments that share a host can set `match`.
- The cookie rule names a cookie. ingress-nginx routes a request to the canary when that cookie's value is `always`.
- `trafficPercent` applies to the requests that do not match. See
  [the API reference](api.md#mode-split-manual-canary) for the limitation.

### Image

When `image` is set, it is used as written.

When `image` is omitted:

- **Dynamic experiments:** the controller uses
  `ghcr.io/saleyn/expo:<tag>`. `feature/checkout-v2` gives
  `ghcr.io/saleyn/expo:feature-checkout-v2`.
- **Synced entries:** the chart uses `<globals.registry>:<tag>`. The chart fails if neither `image` nor
  `globals.registry` is set.

Both make the tag from the branch in the same way: each character that a tag
cannot hold, such as `/`, `#` or `+`, becomes `-`; a leading `-` or `.` is
dropped; and the rest is cut to 128 characters. Letters keep their case. The
build that pushes the image must use the same tag.

## Helm Values Keys

Helm values files are read by `expo lint` and by the chart. They use the same
entry keys as the table above, with these differences:

- `mode` on an entry, or in `globals`, can be `synced` or `dynamic`.
- The `globals` block can also set `registry`, `defaultReplicas` and
  `containerPort`, which apply to synced entries.
- `ingressClassName` and `ingressPaths` set the class and the paths of the canary
  Ingress of synced split entries, in `globals` or on an entry. They must be
  those of the production Ingress for the host, or ingress-nginx does not split
  its traffic. The default is path `/` and no class. Dynamic entries ignore both,
  because the controller copies them from the production Ingress.
- `containerPort` defaults to `8080` for synced entries. It sets the container
  and Service target port.
- `expo lint` and the chart read every key in the table above. Lint accepts
  the same keys as `expo apply`, plus the chart-only globals keys.
- `mode` defaults to `dynamic` in `expo lint`, `expo apply` and the chart.

## Validation

`expo apply` and `expo lint` check the file before any change reaches the
cluster. In one run, `expo apply` validates every entry and applies nothing if
any entry is invalid. The chart fails the render on the rules marked "chart"
in the table below.

| Rule | Where it is enforced |
|---|---|
| Unknown key | `expo apply`, `expo lint` |
| `apiVersion` or `kind` present | `expo apply` |
| `branch` missing | `expo apply`, `expo lint`, the API server, chart |
| Name carries a prefix | `expo apply`, `expo lint`, chart |
| Name with characters other than lowercase letters, digits and `-` | `expo apply`, `expo lint`, admission webhook on create, chart |
| `baselineSelector` with a key or value that is not a valid label, or an empty value | `expo apply`, `expo lint`, admission webhook |
| `mode` not `synced` or `dynamic` | `expo apply`, `expo lint`, chart |
| `mode: synced` | refused by `expo apply`. Render it with the chart. |
| `clusters` and `targetClusters` together | `expo apply` |
| `traffic: split` without `host` | `expo lint`, admission webhook, chart |
| Invalid `traffic` | `expo apply`, `expo lint`, the API server, chart |
| Invalid `workloadType` | `expo apply`, `expo lint`, the API server |
| `ttl` not a positive duration | `expo lint`, admission webhook, reconciler (`TTLError`) |
| Rendered dynamic name over 59 characters, or 52 for a StatefulSet | `expo lint`, admission webhook, reconciler (`NameError`) |
| `ttl` on a synced entry | `expo lint` warning. The chart ignores it. |
| `match`, `router`, `selectByHeader` or `splitBy: user` outside split | `expo lint` warning |
| `selectByHeader` or `splitBy: user` under the nginx backend | `expo lint --traffic-backend nginx`, admission webhook, reconciler. A warning in `expo lint` without `--traffic-backend` |
| `router: external`, `selectByHeader` or `splitBy: user` on a synced entry | `expo lint`, chart |
| `match`, `splitBy: user`, `selectByHeader` or `experimentGroup` with `router: external` | `expo lint`, admission webhook, reconciler |
| `router` not `external` | `expo lint`, the API server |
| `selectByHeader` in `globals` | `expo apply`, `expo lint`, chart |
| `selectByHeader` on an experiment named `production` | `expo lint`, admission webhook, reconciler |
| `splitBy` not `request` or `user` | `expo lint`, the API server |
| `trafficPercent` set to a non-default value on a synced entry | `expo lint` warning |
| `experimentGroup` not kebab-case, or over 63 characters | API server (CRD validation) |
| `experimentGroup` under the nginx backend | `expo lint --traffic-backend nginx`, admission webhook, reconciler. A warning in `expo lint` without `--traffic-backend` |
| `experimentGroup` while the manager runs without `--group-edge-isolation` | admission webhook, reconciler |
| `experimentGroup` on a synced entry | `expo lint` warning. The chart ignores it. |

## Examples

- [`examples/apply/canary.yaml`](https://github.com/saleyn/expo/blob/main/examples/apply/canary.yaml):
  one experiment, 5% canary.
- [`examples/apply/payments-sprint.yaml`](https://github.com/saleyn/expo/blob/main/examples/apply/payments-sprint.yaml):
  a list file with `globals`.
- [`examples/experiments/dual-mode-example.yaml`](https://github.com/saleyn/expo/blob/main/examples/experiments/dual-mode-example.yaml):
  a Helm values file with synced and dynamic entries.
