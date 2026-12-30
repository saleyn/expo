# Helm Templating for Dual-Mode Experiments

This guide shows how to structure Helm templates to support both synced and dynamic experiment modes.

## The Ready-Made Chart

The repository ships this design as a chart in `charts/expo-experiments/`. It
reads the same file that `expo apply` and `expo lint` read, so one file works
with all three:

```bash
# Render the manifests a GitOps tool applies (synced entries) and the
# Experiment resources (dynamic entries).
helm template expo charts/expo-experiments -f examples/experiments/dual-mode-example.yaml

# Or apply the single-experiment form the same way
helm template expo charts/expo-experiments -f examples/apply/canary.yaml
```

Synced entries render as `experiment-syn-<name>` Deployments, Services and,
for split traffic, a canary Ingress. Dynamic entries render as
`experiment-dyn-<name>` Experiment resources. The chart checks the same rules as
`expo lint`: a name must not carry a prefix, split needs a host, and mode must be
`synced` or `dynamic`. `make chart-check`
lints the chart, renders every example, and lints the dual-mode examples and
the example experiment repository with `expo`.
`make chart-golden` compares the rendered output of each example with the saved
file in `charts/expo-experiments/testdata/`. `make chart-golden-update` regenerates
those files after an intended change. `make chart-schema` validates the rendered
objects against Kubernetes 1.30 schemas with kubeconform. Experiment resources
have no built-in schema, so kubeconform skips them.

The sketches below explain the template design. The chart is the working
version.

## Template Structure

The chart forks on the `mode` field. A team writing its own chart follows the same shape:

```yaml
{{- range .Values.experiments }}
{{- if eq .mode "synced" }}

# SYNCED MODE: Render plain Kubernetes objects for GitOps tool
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-{{ .name }}
  namespace: {{ .namespace | default "default" }}
  labels:
    app.kubernetes.io/name: {{ .app }}
    app.kubernetes.io/managed-by: gitops
    experiment: "true"
    experiment-name: {{ .name }}
spec:
  replicas: {{ .replicas | default 1 }}
  selector:
    matchLabels:
      experiment-name: {{ .name }}
  template:
    metadata:
      labels:
        app.kubernetes.io/name: {{ .app }}
        experiment: "true"
        experiment-name: {{ .name }}
    spec:
      containers:
      - name: experiment
        image: {{ .image | default (printf "%s:%s" .registry (regexReplaceAll "[^A-Za-z0-9_.-]" .branch "-")) }}
        ports:
        - containerPort: {{ .containerPort | default 8080 }}
      {{- if .config }}
        env:
        {{- range $k, $v := .config }}
        - name: {{ $k }}
          value: {{ $v | quote }}
        {{- end }}
      {{- end }}

{{- if eq .traffic "split" }}
---
apiVersion: v1
kind: Service
metadata:
  name: experiment-syn-{{ .name }}-svc
  labels:
    app.kubernetes.io/name: {{ .app }}
    experiment: "true"
    experiment-name: {{ .name }}
spec:
  selector:
    experiment-name: {{ .name }}
  ports:
  - port: {{ .containerPort | default 8080 }}
    targetPort: {{ .containerPort | default 8080 }}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: experiment-syn-{{ .name }}-canary
  annotations:
    nginx.ingress.kubernetes.io/canary: "true"
    nginx.ingress.kubernetes.io/canary-weight: "{{ .trafficPercent | default 1 }}"
spec:
  rules:
  - host: {{ .host }}
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: experiment-syn-{{ .name }}-svc
            port:
              number: {{ .containerPort | default 8080 }}
{{- end }}

{{- else if eq .mode "dynamic" }}

# DYNAMIC MODE: Render Experiment CR for Expo
---
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-{{ .name }}
  namespace: {{ .namespace | default "default" }}
  labels:
    app.kubernetes.io/name: {{ .app }}
    app.kubernetes.io/managed-by: expo
spec:
  branch: {{ .branch }}
  workloadType: {{ .workloadType | default "Deployment" }}
  replicas: {{ .replicas | default 1 }}
  traffic: {{ .traffic | default "none" }}
  {{- if eq .traffic "split" }}
  trafficPercent: {{ .trafficPercent | default 1 }}
  host: {{ .host }}
  {{- end }}
  {{- if .ttl }}
  ttl: {{ .ttl | quote }}
  {{- end }}
  {{- if .config }}
  config:
    {{- range $k, $v := .config }}
    {{ $k }}: {{ $v | quote }}
    {{- end }}
  {{- end }}

{{- else }}
# ERROR: mode must be "synced" or "dynamic"
# Got: {{ .mode }}
{{- end }}

{{- end }}
```

## Breaking Down the Template

### 1. Mode Fork at the Top Level

```yaml
{{- range .Values.experiments }}
{{- if eq .mode "synced" }}
  # Synced mode resources...
{{- else if eq .mode "dynamic" }}
  # Experiment CR...
{{- end }}
{{- end }}
```

This is the core pattern: for each experiment, check the `mode` field and render accordingly.

### 2. Synced Mode: Plain Kubernetes Objects

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: experiment-syn-{{ .name }}  # Use syn- prefix
  labels:
    app.kubernetes.io/managed-by: gitops
spec:
  replicas: {{ .replicas | default 1 }}
  # ... pod template based on branch image ...
```

**Key points:**
- Use `experiment-syn-` prefix for pod names
- Add `app.kubernetes.io/managed-by: gitops` label (or specific tool like `argocd`)
- Render plain K8s resources (Deployment, Service, Ingress)
- Set `config` keys as container `env` entries; there is no ConfigMap, and a
  change needs a Git commit

### 3. Dynamic Mode: Experiment CR

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-{{ .name }}  # Use dyn- prefix
  labels:
    app.kubernetes.io/managed-by: expo
spec:
  branch: {{ .branch }}
  workloadType: {{ .workloadType | default "Deployment" }}
  replicas: {{ .replicas | default 1 }}
  traffic: {{ .traffic | default "none" }}
  ttl: {{ .ttl | quote }}  # This is active!
  config:
    {{ all config goes here }}
```

**Key points:**
- Use `experiment-dyn-` prefix for resource names
- Create a single `Experiment` CR (Expo renders the underlying Deployment)
- Include `ttl` field (Expo respects it)
- Copy `config` into the spec; the controller writes it to a ConfigMap and
  mounts it at `/etc/config`, one file per key, not as environment variables

## Testing the Template

Render one experiment file at a time, with the shared globals first. Helm
replaces a list from an earlier `-f` file with the one from a later file, so
passing several experiment files at once renders only the last file's
experiments.

```bash
# Synced entries render plain objects
helm template expo charts/expo-experiments \
  -f config/globals.yaml -f experiments/checkout-v2.yaml | grep "^kind:"

# Dynamic entries render Experiment resources
helm template expo charts/expo-experiments \
  -f config/globals.yaml -f experiments/payment-dynamic.yaml | grep "^kind:"

# Check every file against the API server, one render each
for f in experiments/*.yaml; do
  helm template expo charts/expo-experiments -f config/globals.yaml -f "$f" |
    kubectl apply --dry-run=server -f -
done
```

## Complete Example: experiments/ Directory

```
config/
└── globals.yaml                 # Shared defaults (mode, registry, etc.)
experiments/
├── checkout-v2.yaml            # Single experiment (inherits globals.mode)
├── payments.yaml               # Multiple experiments
└── auth-upgrade.yaml           # Another experiment
```

The templates come from `charts/expo-experiments` in the Expo repository, so the
repository with your experiments holds none.
[`examples/experiment-repo`](https://github.com/saleyn/expo/tree/main/examples/experiment-repo)
is a full example, with an Argo CD ApplicationSet that renders each file as
its own Application.

Where `config/globals.yaml` sets the default mode per cluster/environment:

```yaml
# config/globals.yaml
globals:
  mode: synced                   # Teams without GitOps would set to "dynamic"
  registry: ghcr.io/my-org/my-app
  defaultReplicas: 1
  containerPort: 8080
  traffic: none
  trafficPercent: 10
  workloadType: Deployment
  clusters:
    - staging-eu
    - staging-us
```

An experiment file can override any of these values in its own `globals` block.
Entry keys override both.

## Validation and Deployment

1. **Validate** with `expo lint`:
   ```bash
   expo lint experiments/*.yaml
   ```

2. **Template** one file and check it:
   ```bash
   helm template expo charts/expo-experiments \
     -f config/globals.yaml -f experiments/checkout-v2.yaml > rendered.yaml
   ```

3. **Apply** via GitOps tool or directly:
   ```bash
   # GitOps tool (ArgoCD, Flux, Kargo)
   git push origin feature/my-experiment
   # (GitOps tool syncs automatically)

   # Or apply the render directly
   kubectl apply -f rendered.yaml

   # Dynamic entries can also skip Helm
   expo apply -f experiments/payment-dynamic.yaml
   ```

## Troubleshooting

**Synced mode isn't rendering**: Check that `mode: synced` is either in the experiment YAML or inherited from the `globals` block in `config/globals.yaml`.

**Dynamic mode experiments aren't reconciling**: Verify Expo controller is running and check `kubectl get experiments`.

**Traffic changes aren't taking effect in synced mode**: Remember that synced mode traffic is static (requires Git commit). Use dynamic mode for live traffic dialing.

**TTL field is ignored in synced mode**: This is expected. TTL only works in dynamic mode; in synced mode Git owns cleanup.
