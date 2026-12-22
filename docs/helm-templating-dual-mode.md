# Helm Templating for Dual-Mode Experiments

This guide shows how to structure Helm templates to support both synced and dynamic experiment modes.

## Template Structure

Teams should fork their experiment template based on the `mode` field:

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
        image: {{ .image | default (printf "%s:%s" .registry (.branch | replace "/" "-")) }}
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
    nginx.ingress.kubernetes.io/canary-weight: "{{ .trafficPercent | default 10 }}"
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
  trafficPercent: {{ .trafficPercent | default 10 }}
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
- Do NOT render ConfigMap for environment config (or render but it's static)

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
- Render ConfigMap data inline (Expo handles mounting)

## Testing the Template

Validate both rendering paths:

```bash
# Test synced mode rendering
helm template my-app . --values experiments/globals.yaml --values experiments/checkout-v2.yaml | \
  grep -A 5 "kind: Deployment" | head -20

# Test dynamic mode rendering
helm template my-app . --values experiments/globals.yaml --values experiments/payment-dynamic.yaml | \
  grep -A 5 "kind: Experiment" | head -20

# Validate the full output is valid YAML
helm template my-app . --values experiments/globals.yaml --values experiments/*.yaml | \
  kubectl apply --dry-run=client -f -
```

## Complete Example: experiments/ Directory

```
experiments/
├── globals.yaml                 # Global defaults (mode: synced, registry, etc.)
├── checkout-v2.yaml            # Single experiment (inherits globals.mode)
├── payments.yaml               # Multiple experiments
├── auth-upgrade.yaml           # Another experiment
└── templates/
    └── experiment.yaml         # The template shown above
```

Where `globals.yaml` sets the default mode per cluster/environment:

```yaml
# experiments/globals.yaml
mode: synced                     # Teams without GitOps would set to "dynamic"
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

## Validation and Deployment

1. **Validate** with `expo lint`:
   ```bash
   expo lint experiments/globals.yaml experiments/*.yaml
   ```

2. **Template** and check:
   ```bash
   helm template my-app . --values experiments/globals.yaml --values experiments/*.yaml > /tmp/rendered.yaml
   ```

3. **Apply** via GitOps tool or directly:
   ```bash
   # GitOps tool (ArgoCD, Flux, Kargo)
   git push origin feature/my-experiment
   # (GitOps tool syncs automatically)

   # Or direct apply
   kubectl apply -f /tmp/rendered.yaml
   ```

## Troubleshooting

**Synced mode isn't rendering**: Check that `mode: synced` is either in the experiment YAML or inherited from `globals.yaml`.

**Dynamic mode experiments aren't reconciling**: Verify Expo controller is running and check `kubectl get experiments`.

**Traffic changes aren't taking effect in synced mode**: Remember that synced mode traffic is static (requires Git commit). Use dynamic mode for live traffic dialing.

**TTL field is ignored in synced mode**: This is expected. TTL only works in dynamic mode; in synced mode Git owns cleanup.
