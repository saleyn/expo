# Deployment Guide

This guide covers deploying Expo to production Kubernetes clusters with high availability and webhook support.

## Prerequisites

- Kubernetes 1.20+
- kubectl configured with cluster access
- RBAC permissions to create cluster-wide resources
- (Optional) NGINX Ingress Controller for traffic modes

## Quick Start

### 1. Install CRD

```bash
kubectl apply -f config/crd/bases/expo.aleynikov.org_experiments.yaml
```

### 2. Deploy Controller

Deploy with HA (leader election):

```bash
kubectl apply -f config/manager/manager.yaml
```

Verify deployment:

```bash
kubectl get pod -n expo-system
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### 3. Configure Cluster Name (Optional)

```bash
kubectl set data configmap/cluster-info -n expo-system cluster-name=us-west-1
```

This name is used for:
- Cluster targeting in experiments
- Logging and debugging
- Webhook event filtering

## High Availability Setup

The default deployment uses 2 replicas with leader election:

```yaml
replicas: 2  # 2 controller instances
```

### How It Works

- Both controllers run simultaneously
- Only the **leader** actively reconciles experiments
- Other replicas are **standby** (hot backup)
- Automatic failover within seconds
- Uses Kubernetes Lease resource for leader election

### For Higher Availability

Increase replicas in `config/manager/manager.yaml`:

```yaml
spec:
  replicas: 3  # or more
```

Each replica adds minimal resource overhead (uses shared etcd through leader election).

## Webhook Setup

For automatic experiment cleanup on branch events:

### 1. Create TLS Certificate

The controller needs a certificate for secure webhook communication:

```bash
# Generate self-signed certificate (dev)
openssl req -x509 -newkey rsa:2048 -keyout webhook.key -out webhook.crt \
  -days 365 -nodes -subj "/CN=expo-webhook-service.expo-system.svc"

# Create secret
kubectl create secret tls webhook-server-cert \
  --cert=webhook.crt \
  --key=webhook.key \
  -n expo-system
```

For production, use a proper certificate authority or cert-manager:

```bash
# Install cert-manager (if not already installed)
kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.12.0/cert-manager.yaml

# Create Certificate resource
kubectl apply -f - <<EOF
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: webhook-server-cert
  namespace: expo-system
spec:
  secretName: webhook-server-cert
  duration: 8760h  # 1 year
  renewBefore: 720h  # 30 days
  commonName: expo-webhook-service.expo-system.svc
  dnsNames:
  - expo-webhook-service
  - expo-webhook-service.expo-system
  - expo-webhook-service.expo-system.svc
  issuerRef:
    name: selfsigned
    kind: Issuer
---
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:
  name: selfsigned
  namespace: expo-system
spec:
  selfSigned: {}
EOF
```

### 2. Expose Webhook Service

The webhook service is exposed within the cluster on port 443. To receive external webhooks, create an Ingress:

```bash
kubectl apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: expo-webhook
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
            name: expo-webhook-service
            port:
              number: 443
EOF
```

Replace `webhook.example.com` with your domain.

### 3. Configure Admission Webhook Validation

The admission webhook validates experiment specifications at the Kubernetes API level, including cluster targeting. To enable cluster name validation:

```bash
# Create ConfigMap with valid cluster names
kubectl apply -f - <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: webhook-config
  namespace: expo-system
data:
  valid-clusters: |
    - us-west-1
    - us-east-1
    - eu-central-1
    - ap-southeast-1
EOF
```

The admission webhook will then validate that any `targetClusters` specified in experiments match one of the configured cluster names.

**Example validation error:**
```
kubectl apply -f invalid-cluster.yaml
# Error from server (Forbidden): error when creating "invalid-cluster.yaml": 
# admission webhook "experiments.expo.aleynikov.org" denied the request: 
# Invalid cluster name 'nonexistent'. Valid clusters: us-west-1, us-east-1, eu-central-1, ap-southeast-1
```

**To allow experiments on any cluster**, omit the cluster validation configuration or leave the list empty.

### 4. Configure Git Provider Webhook

See [webhook-setup.md](webhook-setup.md) for provider-specific configuration.

## Monitoring and Logging

### Metrics

Prometheus metrics are exposed on port 8080:

```bash
# Port forward to access metrics
kubectl port-forward -n expo-system \
  deployment/expo-controller-manager 8080:8080

# Query metrics (served over HTTPS; requires a bearer token)
TOKEN=$(kubectl create token expo-controller-manager -n expo-system)
curl -k -H "Authorization: Bearer $TOKEN" https://localhost:8080/metrics
```

Add to Prometheus scrape config:

```yaml
- job_name: 'expo-controller'
  kubernetes_sd_configs:
  - role: pod
    namespaces:
      names:
      - expo-system
  relabel_configs:
  - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_name]
    action: keep
    regex: expo-controller-manager
```

### Logging

View controller logs:

```bash
# Real-time logs
kubectl logs -n expo-system -f \
  -l app.kubernetes.io/name=expo-controller-manager

# Debug logging
kubectl set env deployment/expo-controller-manager \
  -n expo-system \
  LOG_LEVEL=debug
```

Enable structured logging (JSON):

```bash
kubectl set env deployment/expo-controller-manager \
  -n expo-system \
  LOG_FORMAT=json
```

## Multi-Cluster Deployment

To deploy across multiple clusters:

1. **Deploy to each cluster** with different cluster names:

```bash
# Cluster 1: us-west-1
kubectl apply -f config/manager/manager.yaml
kubectl set data configmap/cluster-info -n expo-system cluster-name=us-west-1

# Cluster 2: eu-central-1
kubectl apply -f config/manager/manager.yaml
kubectl set data configmap/cluster-info -n expo-system cluster-name=eu-central-1
```

2. **Deploy experiments with cluster targeting**:

```yaml
apiVersion: expo.aleynikov.org/v1
kind: Experiment
metadata:
  name: experiment-dyn-checkout-v2
spec:
  branch: feature/checkout-v2
  workloadType: Deployment
  targetClusters:
  - us-west-1
  - eu-central-1
```

Experiments are only created on targeted clusters.

## Security Hardening

### 1. Network Policies

Restrict traffic to the controller:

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
      app.kubernetes.io/name: expo-controller-manager
  policyTypes:
  - Ingress
  ingress:
  - from:
    - namespaceSelector:
        matchLabels:
          name: expo-system
    ports:
    - protocol: TCP
      port: 8080  # metrics
  - from:
    - namespaceSelector:  # for webhook
      matchLabels:
        name: kube-system
    ports:
    - protocol: TCP
      port: 8443  # webhook
EOF
```

### 2. Pod Security Policy

Enable restricted PSP:

```bash
kubectl label namespace expo-system \
  pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/audit=restricted
```

### 3. RBAC

The controller uses minimal required permissions. Review ClusterRole permissions in `config/manager/manager.yaml`.

Verify permissions:

```bash
kubectl auth can-i create experiments \
  --as=system:serviceaccount:expo-system:expo-controller-manager

kubectl auth can-i create deployments \
  --as=system:serviceaccount:expo-system:expo-controller-manager
```

### 4. Secret Management

Use sealed secrets or external secret management for webhook secrets:

```bash
# Example with sealed-secrets
kubectl create secret generic github-webhook-secret \
  --from-literal=secret=your-secret \
  -n expo-system | kubeseal -f -
```

## Troubleshooting

### Controller not starting

```bash
# Check logs
kubectl logs -n expo-system deployment/expo-controller-manager

# Check resource requests
kubectl describe pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# Check RBAC
kubectl get clusterrole expo-controller-manager -o yaml
kubectl get clusterrolebinding expo-controller-manager -o yaml
```

### Webhook not working

```bash
# Check service
kubectl get svc -n expo-system expo-webhook-service

# Check certificate
kubectl get secret -n expo-system webhook-server-cert

# Test webhook connectivity
kubectl port-forward -n expo-system \
  svc/expo-webhook-service 8443:443

curl -k https://localhost:8443/health
```

### High CPU/Memory usage

```bash
# Check resource usage
kubectl top pod -n expo-system

# Check for excessive reconciliations
kubectl logs -n expo-system deployment/expo-controller-manager | grep -c "Reconciling"

# Increase resource limits
kubectl set resources deployment/expo-controller-manager \
  -n expo-system \
  --limits=cpu=1,memory=1Gi \
  --requests=cpu=200m,memory=256Mi
```

## Upgrade

To upgrade the controller:

```bash
# Edit image in deployment
kubectl set image deployment/expo-controller-manager \
  -n expo-system \
  manager=expo:new-version

# Monitor rollout
kubectl rollout status deployment/expo-controller-manager -n expo-system

# Check for errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager
```

### Object names after upgrading

Earlier releases named the objects an experiment owns with a doubled prefix,
such as `experiment-experiment-dyn-checkout-v2-svc`. Current releases drop the
extra prefix: the ConfigMap, Service and canary Ingress are
`<experiment>-config`, `<experiment>-svc` and `<experiment>-canary`, for example
`experiment-dyn-checkout-v2-svc`.

After the upgrade, the controller creates the objects under the new names and
deletes the old ones on the next reconcile of each experiment. It deletes an
old-named object only when the experiment controls it. The old canary Ingress is
removed before the new one is applied, so the two never route the same host
together. Check that none are left:

```bash
kubectl get configmap,service,ingress -A -l experiment=true | grep experiment-experiment-
```

## Uninstall

To remove the controller:

```bash
# Delete deployment
kubectl delete -f config/manager/manager.yaml

# Delete CRD (WARNING: deletes all experiments)
kubectl delete -f config/crd/bases/expo.aleynikov.org_experiments.yaml
```

## See Also

- [CLI Reference](cli.md) - Using the expo command
- [Webhook Setup](webhook-setup.md) - Git webhook configuration
- [Architecture](https://github.com/saleyn/expo/blob/main/openspec/changes/archive/2026-12-21-add-experiment-controller-core/design.md) - Design decisions
