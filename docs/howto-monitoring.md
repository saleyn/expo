# Monitor Experiments and Set Up Alerts

The manager exports `expo_*` metrics that describe every experiment, and the
controller-runtime metrics that describe the controller itself. This guide
gets them into Prometheus, builds a small dashboard and adds alerts. Every
series is described in [Metrics](metrics.md).

## 1. Let Prometheus read the endpoint

The endpoint is `https://<pod>:8080/metrics` on each manager pod. It accepts a
bearer token whose identity holds the ClusterRole `metrics-reader`. Bind the
role to Prometheus's service account:

```bash
kubectl create clusterrolebinding prometheus-expo-metrics \
  --clusterrole=metrics-reader \
  --serviceaccount=monitoring:prometheus-k8s   # your Prometheus service account
```

## 2. Scrape every manager pod

Scrape the pods, not one address behind the Service. Only the elected leader
exports the `expo_experiment_*` gauges, and each pod counts the git webhook and
admission requests it served.

**Prometheus Operator.** The chart creates a ServiceMonitor:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --reuse-values --set prometheus.enabled=true
```

The ServiceMonitor's endpoints are the pods behind the metrics Service, so
every replica is scraped. If your Prometheus selects ServiceMonitors by label,
add it with `prometheus.labels`.

The chart's ServiceMonitor does not set `honorLabels`, so Prometheus moves the
experiment's namespace from `namespace` to `exported_namespace`, and
`namespace` holds `expo-system`. Use `exported_namespace` in the queries below,
or patch the ServiceMonitor with `honorLabels: true` on its endpoint.

**Plain Prometheus.** Use the scrape job in
[Deployment: Metrics](deployment.md#metrics).

Check on Prometheus's Targets page that every replica is up, then that exactly
one exports the fleet:

```promql
count by (pod) (expo_experiment_info)
```

It returns one pod, the leader.

## 3. Build a dashboard

Useful panels, all from the manager:

| Panel | Query |
|---|---|
| Experiments by phase | `count by (phase) (expo_experiment_info)` |
| Experiments by traffic mode | `count by (traffic) (expo_experiment_info)` |
| Traffic share of split experiments | `expo_experiment_traffic_percent` |
| Pods not ready | `expo_experiment_pods_desired - expo_experiment_pods_ready > 0` |
| Running experiments that are not ready | `expo_experiment_condition{type="Ready", status="false"} and on (namespace, experiment) expo_experiment_info{phase="Running"}` |
| Experiments with a failing condition | `count by (namespace, experiment, type) (expo_experiment_condition{status="false"})` |
| Auto-disables per day, by reason | `sum by (reason) (increase(expo_experiment_auto_disables_total[1d]))` |
| Git webhook requests, by result | `sum by (provider, result) (rate(expo_git_webhook_events_total[5m]))` |
| Admission denials, by reason | `sum by (reason) (increase(expo_admission_reviews_total{result="denied"}[1h]))` |
| Reconcile errors | `sum(rate(controller_runtime_reconcile_errors_total{controller="experiment"}[5m]))` |

Use `expo_experiment_info` to add the branch, mode or group to another series.
For example, the traffic share labelled with each experiment's branch:

```promql
expo_experiment_traffic_percent
  * on (namespace, experiment) group_left (branch)
expo_experiment_info
```

## 4. Compare the experiment with production

Expo's metrics say where traffic goes, not how the new code behaves. For that,
compare your application's own metrics for the experiment pods with production.
Experiment pods carry the labels `experiment=true` and
`experiment-name=<experiment>`. Copy them onto your application's series in
its scrape job:

```yaml
relabel_configs:
- source_labels: [__meta_kubernetes_pod_label_experiment_name]
  target_label: experiment
```

Production series then have an empty `experiment` label, and each experiment
its own. The error ratio of each side, for an application that exports
`http_requests_total` with a `code` label:

```promql
sum by (experiment) (rate(http_requests_total{code=~"5.."}[5m]))
  / sum by (experiment) (rate(http_requests_total[5m]))
```

## 5. Add alerts

The chart does not ship alert rules. A starting set, as a `PrometheusRule` for
the Prometheus Operator:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: expo
  namespace: expo-system
spec:
  groups:
  - name: expo
    rules:
    - alert: ExpoExperimentFailed
      expr: count by (namespace, experiment) (expo_experiment_info{phase="Failed"}) > 0
      for: 10m
      labels:
        severity: warning
      annotations:
        summary: "Experiment {{ $labels.namespace }}/{{ $labels.experiment }} is Failed"
        description: "Run: expo get {{ $labels.experiment }} -n {{ $labels.namespace }}"

    - alert: ExpoExperimentPodsNotReady
      expr: |
        expo_experiment_condition{type="Ready", status="false"}
          and on (namespace, experiment) expo_experiment_info{phase="Running"}
      for: 15m
      labels:
        severity: warning
      annotations:
        summary: "Experiment {{ $labels.namespace }}/{{ $labels.experiment }} has pods that are not ready"

    - alert: ExpoTrafficNotRouted
      expr: |
        expo_experiment_condition{type="TrafficRouted", status="false"}
          unless on (namespace, experiment) expo_experiment_info{phase="Disabled"}
      for: 10m
      labels:
        severity: warning
      annotations:
        summary: "Traffic routing failed for {{ $labels.namespace }}/{{ $labels.experiment }}"

    - alert: ExpoWebhookSignatureRejections
      expr: sum by (provider) (rate(expo_git_webhook_events_total{result="rejected_signature"}[10m])) > 0
      for: 10m
      labels:
        severity: warning
      annotations:
        summary: "Git webhook requests from {{ $labels.provider }} fail authentication"

    - alert: ExpoNoLeader
      expr: absent(leader_election_master_status{name="1c790434.experimental.k8s.io"} == 1)
      for: 5m
      labels:
        severity: critical
      annotations:
        summary: "No Expo manager replica holds the leader lease; experiments are not reconciled"
```

Notes on the rules:

- `ExpoExperimentFailed` names the experiment, so the first step is
  `expo get`; [Troubleshooting](troubleshooting.md) explains each condition.
- `ExpoExperimentPodsNotReady` uses the `Ready` condition instead of the pod
  counts. When a new image crashes, pods of the last image can keep the counts
  equal, but `Ready` is `False`. It is also `False` during a normal rollout, so
  keep `for` longer than your slowest one.
- `ExpoTrafficNotRouted` leaves out disabled experiments, which keep the
  conditions of their last enabled pass. The reason is on the Experiment:
  `kubectl describe experiment` shows it with an Event for each change.
- `ExpoWebhookSignatureRejections` usually means a provider's secret differs
  from the manager's; see [Webhook Setup](webhook-setup.md).
- `ExpoNoLeader` fires when no replica leads, which also covers a manager that
  is down or not scraped.

## 6. Watch canaries closely

During a canary, put the experiment's traffic share, its pods and your
application's error ratio from step 4 on one dashboard row, filtered to the
experiment. Raise the share only when the experiment's error ratio and latency
match production's; see [Run a canary](howto-canary.md).

## 7. Import the pre-built Grafana dashboard

A ready-made dashboard lives at `config/grafana/dashboard.json`. It covers
every panel from step 3 above, plus a colour-coded fleet table, lifecycle event
bars, and controller-health time series.

**UI.** Grafana → Dashboards → Import → Upload JSON file → select
`config/grafana/dashboard.json` → map the Prometheus datasource → Import.

**API.**

```bash
GRAFANA_URL=http://localhost:3000
GRAFANA_TOKEN=<your-service-account-token>

curl -s -X POST "$GRAFANA_URL/api/dashboards/import" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $GRAFANA_TOKEN" \
  -d "{
    \"dashboard\": $(cat config/grafana/dashboard.json),
    \"folderId\": 0,
    \"overwrite\": true,
    \"inputs\": [{
      \"name\": \"DS_PROMETHEUS\",
      \"type\": \"datasource\",
      \"pluginId\": \"prometheus\",
      \"value\": \"prometheus\"
    }]
  }"
```

Replace `value` with the name your Prometheus datasource has in Grafana.

**Traffic Served % (ingress-nginx)** shows the share of a host's requests that the
experiment really served, next to the share that you set in **Traffic Split %**. It
needs the metrics of ingress-nginx, which its chart leaves off:

```bash
helm upgrade ingress-nginx ingress-nginx --namespace ingress-nginx \
  --repo https://kubernetes.github.io/ingress-nginx \
  --version <installed version> --reuse-values \
  --set controller.metrics.enabled=true \
  --set controller.metrics.serviceMonitor.enabled=true
```

If your Prometheus selects ServiceMonitors by label, add it with
`controller.metrics.serviceMonitor.additionalLabels`. The panel counts requests that
`match` pinned as well, shows experiments that share a host together as
`expo-split-<hash>`, and stays empty with the gateway backend.

> **Namespace label.** The chart's ServiceMonitor does not set `honorLabels`, so
> Prometheus moves the experiment's namespace from `namespace` to
> `exported_namespace`. The dashboard uses `exported_namespace` throughout, and
> the Namespace dropdown is sourced from it. If you use `honorLabels: true`,
> search-replace every `exported_namespace` with `namespace` in the JSON before
> importing.

## 8. Run the traffic-split demo

`hack/demo-traffic-split.sh` creates a canary experiment and steps its traffic
through 5 → 10 → 20 → 30%, then back to 0, while the Grafana dashboard updates in real time.
It is designed to be run live during a demo or recorded for documentation.

```bash
# Point kubectl at a cluster running the Expo controller, then:
GRAFANA_URL=http://localhost:3000 STEP_DELAY=30 hack/demo-traffic-split.sh
```

The script:

1. Creates an `expo-demo` namespace and applies a demo split Experiment.
2. Waits for the `Running` phase (up to two minutes).
3. At each step, patches `spec.trafficPercent` so the controller and audit log
   see the intent.
4. Patches `status.trafficServing` to simulate backend feedback, making
   `expo_experiment_traffic_percent` visible in Grafana immediately without
   needing a live Ingress or Gateway.
5. Keeps the namespace for inspection (`CLEANUP=true` removes it at exit).

> **Note.** In a cluster without a live traffic backend the controller holds the
> experiment in `Pending` because no backend can confirm the split. The script
> patches status directly so the metric animates regardless. In production the
> backend writes `status.trafficServing` after each split is applied.

## 9. Record a live demo with real HTTP traffic

`hack/demo-cluster.sh` creates a fully self-contained k3d cluster with nginx
ingress, Prometheus, Grafana, and the production baseline app pre-installed.
Use it to record a screen capture that shows real HTTP traffic splitting between
production and canary pods.

### One-time setup (≈ 10 min)

```bash
# Build the controller image and bootstrap the cluster.
hack/demo-cluster.sh

# When it finishes, follow the printed instructions:
export KUBECONFIG=/tmp/kubeconfig-expo-demo

# Start the Grafana port-forward in the background.
kubectl port-forward -n monitoring svc/monitoring-grafana 3000:80 &

# Open http://localhost:3000  →  admin / admin
# Navigate to Dashboards → Expo Controller and filter Namespace = expo-demo.

# Confirm the production app responds.
curl -s -H 'Host: demo.example.com' http://localhost:8080/
# → PRODUCTION
```

### Record the demo

```bash
# Start your screen recorder, then run:
TRAFFIC_GEN=true STEP_DELAY=30 hack/demo-traffic-split.sh
```

With `TRAFFIC_GEN=true` the demo script sends **5 req/s** to
`http://localhost:8080/` with `Host: demo.example.com`. The nginx ingress
routes requests according to the canary weight; responses containing
`PRODUCTION` come from the production deployment, and the default nginx page
comes from the experiment pod. Every 20 requests the script prints a live
count:

```
[traffic] total=100   production= 90%  canary= 10%
[traffic] total=120   production= 80%  canary= 20%
```

The `Traffic Split %` panel in Grafana rises from 5 → 10 → 20 → 30 as the
demo runs. The 30% step is over the default
[traffic budget of a host](api.md#traffic-budget-of-a-host), so
`hack/demo-cluster.sh` annotates the production Ingress with a budget of 30. The `Pods Ready / Desired` panel shows 2/2 for the experiment pod
throughout.

### Variable reference

| Variable | Default | Purpose |
|---|---|---|
| `TRAFFIC_GEN` | `false` | Enable the HTTP traffic loop |
| `TRAFFIC_RPS` | `5` | Requests per second |
| `APP_HOST` | `localhost:8080` | Ingress host:port |
| `APP_HOST_HEADER` | `demo.example.com` | HTTP `Host` header |
| `STEP_DELAY` | `30` | Seconds to hold each traffic level |
| `CLEANUP` | `false` | Delete the namespace when the script exits |
| `GRAFANA_URL` | `http://localhost:3000` | URL printed in the console |

### Teardown

```bash
hack/demo-cluster.sh --teardown
```
