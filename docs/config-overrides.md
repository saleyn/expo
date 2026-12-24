# Experiment Configuration

How an experiment gets its settings, how shared defaults combine with
per-experiment values, and how to keep an experiment's settings close to
production.

## The `config` Field

`config` is a map of string keys to string values. How it reaches the pods
depends on the mode:

| Mode | Created by | Delivered as |
|------|------------|--------------|
| dynamic (`expo apply`, or the chart's dynamic entries) | the controller | the ConfigMap `experiment-dyn-<name>-config`, mounted in the first container at `/etc/config`, one file per key |
| synced (the chart's synced entries) | Helm | `env` entries on the experiment container, one variable per key |

Write the application to read either form, or keep an experiment in one mode.
A dynamic experiment does not get its keys as environment variables.

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
config:
  CHECKOUT_VERSION: "2"
  PAYMENT_PROVIDER: stripe_v3
  LOG_LEVEL: debug
```

```bash
expo apply -f checkout-v2.yaml
kubectl get configmap experiment-dyn-checkout-v2-config -n production -o yaml
kubectl exec -n production deploy/experiment-dyn-checkout-v2 -- cat /etc/config/LOG_LEVEL
# debug
```

The controller owns that ConfigMap. Change it by changing `config` and applying
the file again; an edit to the ConfigMap itself is overwritten. A mounted
ConfigMap reaches running pods after the kubelet's sync delay, so an
application that reads the files at startup needs a restart to see new values.

Keep secrets out of `config`: the values sit in the Experiment and the
ConfigMap in plain text.

## Shared Defaults

Defaults come from three layers, lowest first: `config/globals.yaml`, the
`globals` block of the experiment file, then the experiment's own keys. A
higher layer replaces a key from a lower layer, and `config` is replaced as a
whole, not merged key by key. See
[Experiment File Reference](experiment-file.md#globals).

```yaml
# config/globals.yaml
globals:
  config:
    LOG_LEVEL: info
    TIMEOUT_MS: "3000"
```

```yaml
# experiments/payment-retry.yaml
branch: feature/payment-retry
config:
  LOG_LEVEL: debug
  RETRY_COUNT: "1"
```

The experiment gets `LOG_LEVEL=debug` and `RETRY_COUNT=1` only. `TIMEOUT_MS`
is gone, because the experiment's `config` replaced the one from globals. To
keep a shared key, repeat it:

```yaml
config:
  LOG_LEVEL: debug
  RETRY_COUNT: "1"
  TIMEOUT_MS: "3000"
```

Print the result before applying to check what an experiment will get:

```bash
expo apply -f experiments/payment-retry.yaml --dry-run
```

## Starting From Production Settings

Expo does not merge `config` with a production ConfigMap. To run the
experiment with production's settings, copy production's pod template with
`baselineSelector`:

```yaml
# db-optimization.yaml
branch: feature/db-opt
namespace: production
image: registry.example.com/app:feature-db-opt
baselineSelector:
  app: api
config:
  DB_QUERY_CACHE_ENABLED: "true"
  DB_CACHE_TTL: "600"
```

The experiment pods then keep production's `env`, `envFrom`, volumes and
resources, with the experiment image in the first container. The `config`
keys are added as files under `/etc/config`; they do not replace production
environment variables. An application that should prefer an experiment value
reads `/etc/config/<KEY>` first and falls back to its environment.

Use an empty `config` and a baseline when the experiment should run exactly
like production apart from the image. Leave out `baselineSelector` when the
experiment must not inherit production's settings, for example while testing
a new auth or payment provider; then every setting it needs goes in `config`.

## Common Patterns

Feature flags:

```yaml
config:
  FEATURE_NEW_CHECKOUT: "true"
  FEATURE_ONE_CLICK_BUY: "true"
  FEATURE_SAVE_CARDS: "false"
```

A new provider, with more debugging while it runs:

```yaml
config:
  PAYMENT_PROVIDER: stripe_v3
  PAYMENT_TIMEOUT_MS: "10000"
  LOG_LEVEL: debug
```

Tighter limits, to test under pressure:

```yaml
config:
  CACHE_MAX_SIZE_MB: "100"
  POOL_SIZE: "10"
  TIMEOUT_MS: "2000"
```

Quote numbers and booleans. Every value is a string, and `expo lint` rejects
a value that YAML reads as a number or boolean.

## Troubleshooting

### Config not applying

```bash
# What the Experiment asks for
kubectl get experiment experiment-dyn-<name> -n <namespace> \
  -o jsonpath='{.spec.config}'

# What the controller wrote
kubectl get configmap experiment-dyn-<name>-config -n <namespace> -o yaml

# What the pod sees
kubectl exec -n <namespace> deploy/experiment-dyn-<name> -- ls /etc/config
```

If the ConfigMap is missing, `config` is empty. Check whether a higher layer
replaced it with an empty map, using `expo apply --dry-run`.

### A shared key disappeared

The experiment set its own `config`, which replaced the one from globals.
Repeat the shared keys in the experiment, as in [Shared Defaults](#shared-defaults).

### Comparing with production

```bash
kubectl get configmap experiment-dyn-<name>-config -n <namespace> \
  -o jsonpath='{.data}' > experiment.json
kubectl get configmap app-config -n <namespace> \
  -o jsonpath='{.data}' > production.json
diff <(jq -S . production.json) <(jq -S . experiment.json)
```

## See Also

- [Experiment File Reference](experiment-file.md) - globals and file layers
- [API Reference](api.md) - the `config` and `baselineSelector` fields
- [Best Practices](best-practices.md) - configuration patterns
