# Deployment Guide

This guide covers installing and running the Expo controller: the install
options, every manager flag, high availability, git and admission webhooks,
metrics, several clusters and hardening.

## Prerequisites

- Kubernetes 1.20+
- kubectl configured with cluster access
- RBAC permissions to create cluster-wide resources
- (Optional, for split traffic) ingress-nginx, or the Gateway API CRDs with a
  Gateway implementation; see [Choose the Traffic Backend](#3-choose-the-traffic-backend-optional)

## Install

### 1. Deploy the Controller

Each option installs the CRD, the RBAC and the manager in `expo-system`.

**Release manifest** (no checkout needed). It is rendered from the kustomize
manifests in `config/`, so it runs 2 replicas and starts the git webhook
server on `:8444`:

```bash
kubectl apply -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

**Helm** (chart in `dist/chart`, configured through values). The chart runs 1
replica by default; see [High Availability](#high-availability):

```bash
helm install expo dist/chart --namespace expo-system --create-namespace
```

The chart installs `ghcr.io/saleyn/expo` at the chart's `appVersion`. Set
`manager.image.tag` for another release, or `make helm-deploy IMG=<image>` from
a checkout.

**From a checkout** with kustomize, using your own image:

```bash
make deploy IMG=<registry>/expo:<tag>
```

Verify the deployment:

```bash
kubectl -n expo-system rollout status deployment/expo-controller-manager
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### 2. Configure Cluster Name (Optional)

```bash
kubectl create configmap cluster-info -n expo-system \
  --from-literal=cluster-name=us-west-1
```

The controller takes its name from the `CLUSTER_NAME` environment variable,
else from the `cluster-name` key of `expo-system/cluster-info`, else uses
`default-cluster`. The chart fills `CLUSTER_NAME` from that ConfigMap when the
pod starts, so after changing the name restart the manager:
`kubectl rollout restart deployment/expo-controller-manager -n expo-system`.

An experiment with `targetClusters` runs only on a controller whose name is in
that list; the others skip it, and remove what it ran there when a change to the
list drops their cluster. A failure to read the cluster name is retried, never
taken as another cluster's name. See
[Run experiments across several clusters](howto-multi-cluster.md).

### 3. Choose the Traffic Backend (Optional)

Split traffic runs on ingress-nginx by default. To weight Gateway API
`HTTPRoute`s instead, set the manager's `--traffic-backend` flag.

With kustomize, edit the flag in `config/manager/manager.yaml`:

```yaml
        args:
          - --leader-elect
          - --traffic-backend=gateway   # nginx (default), gateway or auto
```

With Helm, set the `manager.trafficBackend` value:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set manager.trafficBackend=gateway
```

The chart refuses any value other than `nginx`, `gateway` or `auto`.

To share one membership tag across services (`experimentGroup`), also set
`manager.groupEdgeIsolation=true`. It declares that the edge routes strip
inbound tags. See [tag propagation](tag-propagation.md).

`auto` picks `gateway` when the cluster serves `HTTPRoute`, and `nginx`
otherwise. The manager logs the backend it resolved at startup:

```bash
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep 'Resolved traffic backend'
```

Experiment files do not change between backends. The gateway backend's
prerequisites, and how it edits the production route, are in
[Traffic backends](api.md#traffic-backends); the steps are in
[Switch to the Gateway API backend](howto-gateway-backend.md). When the
manager starts, it removes the split routing the other backend left: canary
Ingresses under `gateway`, and experiment weights and rules on HTTPRoutes under
`nginx`. Running split experiments then move to the new backend on their next
pass.

## Manager Flags

The manager is configured by its command-line flags. With kustomize, edit the
`args` of the manager container in `config/manager/manager.yaml`. With Helm,
use the chart value where there is one, and otherwise add the flag to
`manager.args`. `manager.args` replaces the chart's default list, so keep
`--leader-elect` and `--git-webhook-addr=:8444` in it:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set-json 'manager.args=["--leader-elect","--git-webhook-addr=:8444","--experiment-image-repository=registry.example.com/apps/checkout"]'
```

**Expo flags**

| Flag | Default | Chart value | Meaning |
|---|---|---|---|
| `--traffic-backend` | `nginx` | `manager.trafficBackend` | Data plane for split traffic: `nginx`, `gateway` or `auto`. |
| `--group-edge-isolation` | `false` | `manager.groupEdgeIsolation` | Declares that the edge routes strip inbound experiment tags. `experimentGroup` needs it. |
| `--git-webhook-addr` | empty (off) | `manager.args` (default `:8444`) | Address of the git webhook server. Empty turns it off. |
| `--valid-cluster-names` | empty (any) | `manager.args` | Comma-separated cluster names that `targetClusters` may use. Another name is a spec error, and admission refuses it. |
| `--experiment-image-repository` | `ghcr.io/saleyn/expo` | `manager.args` | Repository of experiments that set no `image`. The branch is the tag, with each `/` as `-`. |
| `--allowed-image-registries` | empty (any) | `manager.args` | Comma-separated registries or repository prefixes that `image` may name, such as `ghcr.io/my-org`. Other images are a spec error, and admission refuses them. |
| `--max-traffic-percent` | `100` (no cap) | `manager.args` | Largest `trafficPercent` a split experiment may request, from 1 to 100. Requests that match `match` are not counted. |
| `--default-host-traffic-percent` | `20` | `manager.defaultHostTrafficPercent` | Largest share of a host's traffic that its split experiments may take together, from 0 to 50. An operator allows one application more with an [annotation](api.md#traffic-budget-of-a-host). |
| `--external-router-drain` | `30s` | `manager.externalRouterDrain` | How long the pods of an experiment with `router: external` stay after its share became 0. 0 or more. See [External routers](#external-routers). |
| `--drop-baseline-service-account` | `false` | `manager.args` | Run pods copied from a baseline under the namespace's default service account, with no token mounted. |
| `--allow-baseline-claims` | `false` | `manager.args` | Let pods copied from a baseline mount its writable persistent volume claims. Without it such a baseline is a spec error, because the experiment would write to production's data. |

**Controller-runtime flags**

| Flag | Default | Chart value | Meaning |
|---|---|---|---|
| `--leader-elect` | `false` | `manager.args` (on by default) | Leader election, so that only one replica reconciles. Keep it on with more than one replica. |
| `--metrics-bind-address` | `0` (off) | `metrics.enabled`, `metrics.port` | Address of the metrics endpoint. The manifests use `:8080`. |
| `--metrics-secure` | `true` | `metrics.secure` | Serve metrics over HTTPS with token authentication. `false` serves plain HTTP. |
| `--metrics-cert-path`, `--metrics-cert-name`, `--metrics-cert-key` | empty, `tls.crt`, `tls.key` | `certManager.enabled` | Serving certificate of the metrics endpoint. Without one the manager makes a self-signed certificate. |
| `--health-probe-bind-address` | `:8081` | `manager.healthProbe.port` | Address of `/healthz` and `/readyz`. |
| `--webhook-port` | `9443` | `webhook.enabled`, `webhook.port` | Port of the admission webhook server. `-1` turns it off. The kustomize manifests use `8443`. |
| `--webhook-cert-path`, `--webhook-cert-name`, `--webhook-cert-key` | empty, `tls.crt`, `tls.key` | `certManager.enabled` | Serving certificate of the admission webhook. |
| `--enable-http2` | `false` | `manager.args` | Allow HTTP/2 on the metrics and webhook servers. |
| `--zap-log-level`, `--zap-encoder` | `debug`, `console` | `manager.args` | Log level and format. The manager logs in zap's development mode, hence the defaults; see [Logging](#logging). |

The manager also reads environment variables: `CLUSTER_NAME` (see
[Configure Cluster Name](#2-configure-cluster-name-optional)) and one git
webhook secret per provider (see [Git Webhooks](#git-webhooks)).

### External routers

An experiment with `router: external` gets its requests from a proxy that Expo does not
configure, so Expo gives that proxy time to leave. When the experiment ends, it:

1. publishes a share of 0;
2. waits for the time of `--external-router-drain`;
3. deletes the pods and the Service. For a deleted Experiment, the finalizer holds the
   deletion until then.

Set the time to more than the slowest proxy takes to notice a change, plus its longest
request:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set manager.externalRouterDrain=2m
```

Deleting an Experiment in the foreground skips the wait, because Kubernetes then deletes
the pods itself. Argo CD prunes this way unless the sync option
`PrunePropagationPolicy=background` is set. See
[Let your own proxy divide the traffic](howto-external-router.md).

## High Availability

The kustomize manifests and the release manifest run 2 replicas. The chart runs
1 by default; raise it with `manager.replicas`:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set manager.replicas=2
```

With kustomize, set `spec.replicas` in `config/manager/manager.yaml`.

### How It Works

- Every replica runs and keeps its own cache of the objects it watches.
- Leader election, through the Lease `1c790434.experimental.k8s.io` in
  `expo-system`, picks one leader. Only the leader reconciles experiments.
- The other replicas are standby. One takes over within seconds when the
  leader stops.
- Only the leader exports the `expo_experiment_*` gauges and disables
  experiments whose TTL has passed. Git webhook and admission requests reach
  whichever replica the Service picks, and every replica serves them, standby
  ones included. So a merge or a branch deletion is counted on the replica that
  got the request. Scrape every replica and sum counters across pods; see
  [Metrics](#metrics).

Each replica holds its own watches on the API server, so a replica costs one
more set of watches and its memory, even while it is standby. Two replicas are
enough for most clusters.

## Git Webhooks

The git webhook server disables experiments when their branch is deleted, or
merged with `disableOnMerge: true`. It runs when `--git-webhook-addr` is set,
which both the release manifest and the chart do (`:8444`).

The server speaks plain HTTP on `/webhook/github`, `/webhook/gitlab` and
`/webhook/gitea`. The release manifest, the kustomize manifests and the chart
expose it as `git-webhook-service` (port 80, targeting 8444). In the chart,
`gitWebhook.enabled: false` leaves the Service out. The Service targets the
manager's `git-webhook` container port, 8444, so keep that port in
`--git-webhook-addr`.

An API server that is briefly unavailable does not lose an event: the server
retries the disable for a few seconds. When it still fails, the manager logs
`Failed to disable experiment` and answers the delivery with 500, so the
provider shows it as failed. Send it again from the provider's webhook page;
disabling an experiment twice is harmless.

Put TLS in front of the Service with an Ingress or load balancer:

```bash
kubectl apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: git-webhook-service
  namespace: expo-system
spec:
  ingressClassName: nginx
  tls:
  - hosts:
    - webhook.example.com
    secretName: webhook-tls-cert
  rules:
  - host: webhook.example.com
    http:
      paths:
      - path: /webhook
        pathType: Prefix
        backend:
          service:
            name: git-webhook-service
            port:
              number: 80
EOF
```

Replace `webhook.example.com` with your domain. Each provider's requests are
checked against that provider's secret, read from `GITHUB_WEBHOOK_SECRET`,
`GITLAB_WEBHOOK_SECRET` or `GITEA_WEBHOOK_SECRET`; the manifests fill them from
the Secrets `github-webhook-secret`, `gitlab-webhook-secret` and
`gitea-webhook-secret` (key `secret`). The provider settings are in
[Webhook Setup](webhook-setup.md).

## Admission Validation

### 1. Enable the Admission Webhook

The admission webhook checks each Experiment when it is created or updated, and
the API server rejects an invalid one before it is stored. It is not part of the
default deployment, because it needs cert-manager in the cluster:

```bash
kubectl apply -k config/webhook
```

This creates the Service `webhook-service` (port 443, targeting 8443), a
self-signed Issuer and a serving Certificate, stored in the
`webhook-server-cert` Secret that the controller already mounts, and a
ValidatingWebhookConfiguration named `experiments.expo.aleynikov.org` that
cert-manager fills with the CA. Experiments must then be named `experiment-dyn-*`,
and split experiments must set `host`, as the rules in [api.md](api.md) describe.

### 2. Restrict Cluster Names (Optional)

To restrict `targetClusters` to known names, pass the manager flag
`--valid-cluster-names`:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set-json 'manager.args=["--leader-elect","--git-webhook-addr=:8444","--valid-cluster-names=us-west-1,us-east-1,eu-central-1,ap-southeast-1"]'
```

The webhook then rejects an experiment whose `targetClusters` names a cluster
outside the list:

```
kubectl apply -f invalid-cluster.yaml
# Error from server (Forbidden): error when creating "invalid-cluster.yaml":
# admission webhook "experiments.expo.aleynikov.org" denied the request:
# Invalid cluster name 'nonexistent'. Valid clusters: us-west-1, us-east-1, eu-central-1, ap-southeast-1
```

To allow experiments on any cluster, leave out `--valid-cluster-names`.

## Monitoring and Logging

### Metrics

The metrics endpoint listens on port 8080, over HTTPS with bearer-token
authentication. The token's identity needs the ClusterRole `metrics-reader`.
Every replica serves its own metrics, and only the leader exports the
`expo_experiment_*` gauges, so look at each pod rather than through the
Service:

```bash
kubectl create clusterrolebinding expo-metrics-me \
  --clusterrole=metrics-reader \
  --serviceaccount=expo-system:expo-controller-manager
TOKEN=$(kubectl create token expo-controller-manager -n expo-system)

for pod in $(kubectl get pods -n expo-system -l control-plane=controller-manager -o name); do
  kubectl port-forward -n expo-system "$pod" 8080:8080 >/dev/null & pf=$!
  sleep 2
  echo "== $pod"
  curl -sk -H "Authorization: Bearer $TOKEN" https://localhost:8080/metrics | grep -c '^expo_experiment_info'
  kill $pf
done
```

The leader prints the number of experiments, and the standby prints `0`.

With the Prometheus Operator, set `prometheus.enabled=true` in the chart for a
ServiceMonitor. With a plain Prometheus, scrape every manager pod. Its service
account needs the `metrics-reader` ClusterRole:

```yaml
- job_name: expo-controller
  honor_labels: true   # keep the experiment's namespace label on expo_* series
  scheme: https
  authorization:
    credentials_file: /var/run/secrets/kubernetes.io/serviceaccount/token
  tls_config:
    insecure_skip_verify: true   # the manager's certificate is self-signed
  kubernetes_sd_configs:
  - role: pod
    namespaces:
      names:
      - expo-system
  relabel_configs:
  - source_labels: [__meta_kubernetes_pod_label_control_plane]
    action: keep
    regex: controller-manager
  - source_labels: [__meta_kubernetes_pod_container_port_number]
    action: keep
    regex: "8080"
  - source_labels: [__meta_kubernetes_namespace]
    target_label: namespace
  - source_labels: [__meta_kubernetes_pod_name]
    target_label: pod
```

The `namespace` and `pod` labels name the scraped manager pod. The `expo_*`
series carry their own `namespace` label, the experiment's namespace, and
`honor_labels: true` keeps it. Without it, Prometheus moves the experiment's
namespace to `exported_namespace`.

Every series is described in [Metrics](metrics.md), and
[Monitor experiments and set up alerts](howto-monitoring.md) walks through
dashboards and alerts.

### Logging

View controller logs:

```bash
kubectl logs -n expo-system -f \
  -l app.kubernetes.io/name=expo-controller-manager
```

The manager logs through zap. Set the level and format with its flags, added
to `manager.args` beside the chart's defaults:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --set-json 'manager.args=["--leader-elect","--git-webhook-addr=:8444","--zap-log-level=debug","--zap-encoder=json"]'
```

`--zap-log-level` takes `debug`, `info`, `error` or a number for more detail;
`--zap-encoder` takes `json` or `console`.

## Multi-Cluster Deployment

Install the controller in each cluster with its own cluster name, then apply
the same experiment file everywhere. Only the clusters in its `targetClusters`
create the workload. The steps are in
[Run experiments across several clusters](howto-multi-cluster.md).

## Security Hardening

### 1. Network Policies

Allow only the traffic the controller serves: metrics from your monitoring
namespace, admission requests from the API server, and git webhooks from the
ingress controller. With `networkPolicy.enabled=true` the chart creates a policy
that accepts metrics requests only from namespaces labeled `metrics=enabled` and
leaves the other ports open:

```bash
kubectl label namespace monitoring metrics=enabled
```

A stricter policy looks like this; adjust the namespaces to your cluster:

```bash
kubectl apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: expo-controller-network-policy
  namespace: expo-system
spec:
  podSelector:
    matchLabels:
      control-plane: controller-manager
  policyTypes:
  - Ingress
  ingress:
  - from:  # metrics
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: monitoring
    ports:
    - protocol: TCP
      port: 8080
  - ports:  # admission webhook, called by the API server
    - protocol: TCP
      port: 8443
  - from:  # git webhooks, through the ingress controller
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: ingress-nginx
    ports:
    - protocol: TCP
      port: 8444
  - ports:  # kubelet probes
    - protocol: TCP
      port: 8081
EOF
```

The API server's source address varies by cluster, so the admission rule above
admits any source on 8443.

### 2. Pod Security Admission

Enforce the `restricted` Pod Security Standard on the controller's namespace.
The manager pod already meets it:

```bash
kubectl label namespace expo-system \
  pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/audit=restricted
```

### 3. RBAC

The manager runs as the service account `expo-controller-manager`, bound to the
ClusterRole `manager-role` by `manager-rolebinding`. The role is generated from
the controller's RBAC markers into `config/rbac/role.yaml`; review it there.

Verify permissions:

```bash
kubectl auth can-i create experiments \
  --as=system:serviceaccount:expo-system:expo-controller-manager

kubectl auth can-i create deployments \
  --as=system:serviceaccount:expo-system:expo-controller-manager

kubectl auth can-i create events.events.k8s.io \
  --as=system:serviceaccount:expo-system:expo-controller-manager
```

### 4. Who May Create Experiments

Creating an Experiment amounts to deploying to production in its namespace:

- `image` can name any image, unless `--allowed-image-registries` limits it.
- With `baselineSelector`, the experiment copies a production pod, including
  its service account, environment and mounted Secrets, and Kubernetes gives
  each new pod a token for that service account. `--drop-baseline-service-account`
  runs the copy under the default service account instead; the environment and
  Secret volumes stay, because the application usually needs them to start.
- A split experiment can take up to `trafficPercent` of a host's requests,
  plus every request that matches `match` or, with `selectByHeader`, names it.
  All of them on one host together stay
  within its [traffic budget](api.md#traffic-budget-of-a-host), 20% by default
  (`--default-host-traffic-percent`). `--max-traffic-percent` also caps the
  percentage of each one. Whoever can edit production Ingresses or `HTTPRoute`s
  can raise the budget.

Grant `create` and `update` on `experiments` only to people and CI identities
that may deploy to those namespaces, and set the flags above to the cluster's
policy. Admission (see [Admission Validation](#admission-validation)) refuses
violations before they are stored; without it, the reconciler marks them
`Failed` and runs nothing.

### 5. Secret Management

Use sealed secrets or external secret management for git webhook secrets:

```bash
# Example with sealed-secrets
kubectl create secret generic github-webhook-secret \
  --from-literal=secret=your-secret \
  -n expo-system --dry-run=client -o yaml | kubeseal -o yaml | kubectl apply -f -
```

## Troubleshooting

### Controller not starting

```bash
# Check logs
kubectl logs -n expo-system deployment/expo-controller-manager

# Check resource requests
kubectl describe pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# Check RBAC
kubectl get clusterrole manager-role -o yaml
kubectl get clusterrolebinding manager-rolebinding -o yaml
```

### Git webhook not working

```bash
# Check the Service
kubectl get svc -n expo-system git-webhook-service

# Test the server directly
kubectl port-forward -n expo-system svc/git-webhook-service 8444:80
curl http://localhost:8444/health
```

### High CPU/Memory usage

```bash
# Check resource usage
kubectl top pod -n expo-system

# Check for excessive reconciliations
kubectl logs -n expo-system deployment/expo-controller-manager | grep -c "Reconciling Experiment"

# Increase resource limits
kubectl set resources deployment/expo-controller-manager \
  -n expo-system \
  --limits=cpu=1,memory=1Gi \
  --requests=cpu=200m,memory=256Mi
```

## Upgrade

With Helm, upgrade the release; with kustomize or the release manifest, apply
the new release's manifest:

```bash
helm upgrade expo dist/chart --namespace expo-system --reuse-values \
  --set manager.image.tag=<version>
# or
kubectl apply -f https://github.com/saleyn/expo/releases/download/<version>/install.yaml

kubectl rollout status deployment/expo-controller-manager -n expo-system
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### Changes in the next release

- **External routers.** The new field `router: external` leaves the split of a host to a
  proxy of your own; see
  [Let your own proxy divide the traffic](howto-external-router.md). It needs the new
  CRD. Before you roll back to an earlier release, disable these experiments: an earlier
  manager ignores the field and routes them with the backend of the cluster.

### Changes in 0.3.0

- **The `all` traffic mode is removed.** `traffic` is `none` or `split`. The API
  server rejects a new or changed Experiment with `traffic: all`, and so do
  `expo lint` and the chart. Before the upgrade, change such experiments to
  `split` with an explicit `trafficPercent` and a `host`, or to `none`.
- **Pinning users.** New fields `splitBy: user` and `selectByHeader`, on the
  gateway backend. Both are off by default; see
  [Keep users on one side of a split](howto-pin-users.md).
- **Restoring a route.** An experiment that could not put back all of a
  production `HTTPRoute` now says so in the condition `RestoreSkipped`; see
  [What happens to the route when an experiment ends](howto-gateway-backend.md#what-happens-to-the-route-when-an-experiment-ends).
- **CRD.** The new fields need the new CRD. The release manifest and the chart
  both bring it.

### Changes in 0.2.2

- **Shared hosts.** Several `split` experiments in a namespace can now use one
  host. Before, the second one was refused. Under the nginx backend they share an
  nginx Deployment, `expo-split-<hash>`, whose image `nginx:stable-alpine` the
  cluster must be able to pull. Before you roll back to an earlier release, leave
  one `split` experiment per host.
- **Traffic budget.** The `split` experiments on one host now get at most 20% of
  its traffic, and a single experiment too. A running experiment with a higher
  `trafficPercent` is `Failed` with reason `HostBudgetExceeded` after the
  upgrade. To keep it running, annotate the production Ingress or `HTTPRoute`
  with `expo.aleynikov.org/max-traffic-percent` before the upgrade, or set a
  higher default for the cluster, up to 50, with `--default-host-traffic-percent`;
  see [Traffic budget of a host](api.md#traffic-budget-of-a-host).

### Changes in 0.2.1


- **Synced StatefulSets.** The chart now sets `serviceName` to a new headless
  Service, `experiment-syn-<name>-headless`, which gives the pods DNS names.
  Kubernetes does not allow this field to change, so the update of an existing
  synced StatefulSet is refused. Delete the StatefulSet once and let the GitOps
  tool create it again. With `--cascade=orphan` its pods keep running meanwhile:
  `kubectl delete statefulset experiment-syn-<name> --cascade=orphan`. Dynamic
  StatefulSets are not affected.
- **Derived names.** A branch with a `.`, such as `release/1.2`, now gives the
  name `release-1-2`. Such an experiment gets a new name when its file is applied
  again. Delete the one with the old name, or set `name`. Other names that
  Kubernetes accepted are unchanged.
- **nginx backend.** A `split` experiment whose host no production Ingress serves
  is now `Failed` with reason `NoMatchingIngress`. Before, it was shown as
  `Running` although it got no traffic.

## Uninstall

Delete or disable running experiments first, while the controller still runs,
so that each one restores the production routing it changed. A split
experiment carries the finalizer `expo.aleynikov.org/routing`, which the
controller removes once the routing is undone; without a controller, its
deletion waits. Then remove the controller:

```bash
helm uninstall expo -n expo-system   # Helm; the chart keeps the CRD
# or
make undeploy                        # kustomize, from a checkout
# or
kubectl delete -f https://github.com/saleyn/expo/releases/latest/download/install.yaml
```

Deleting the CRD deletes every Experiment:

```bash
kubectl delete crd experiments.expo.aleynikov.org
```

If an Experiment is stuck deleting because the controller is already gone,
restore the production route by hand (see the `expo.aleynikov.org/split`
annotation on it) and remove the finalizer:

```bash
kubectl patch experiment <name> -n <namespace> --type=merge -p '{"metadata":{"finalizers":null}}'
```

## See Also

- [CLI Reference](cli.md) - Using the expo command
- [Webhook Setup](webhook-setup.md) - Git webhook configuration
- [Architecture](architecture.md) - Components, the reconcile loop and traffic
  routing
