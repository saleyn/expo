# Proposal

## Why

Today, teams choose between two experiment workflows:

- **Helm + ArgoCD (synced)**: Experiments declared in Git, ArgoCD syncs, declarative and auditable, but the traffic dial is a commit-and-sync cycle, and TTL cleanup is manual or requires a separate controller.
- **Expo (dynamic)**: Experiments live as `Experiment` CRs, Expo owns the dial and TTL, imperative and responsive, but runs outside Git source-of-truth and conflicts with ArgoCD's self-heal if both try to manage the same resources.

Teams want to use the same input file (the Helm `experiments/` directory) for both modes, switching by declaring a `mode: synced` or `mode: dynamic` field. This requires Helm to render **different downstream artifacts** per mode: synced mode produces plain Deployment/Service/Ingress YAML for ArgoCD, dynamic mode produces `Experiment` CRs for Expo. By routing to two different engines, only one controller ever owns a given resource, eliminating the drift war.

## What Changes

1. **Helm experiment templates gain a `mode` field** (required, enum: `synced` or `dynamic`)
2. **Helm rendering forks on mode**:
   - `mode: synced` → render as plain Deployment/Service/Ingress YAML, intended for ArgoCD sync
   - `mode: dynamic` → render as `Experiment` CR, intended for Expo reconciliation
3. **Experiment pod naming prefixes differ by mode**:
   - `mode: synced` → `experiment-syn-<name>`
   - `mode: dynamic` → `experiment-dyn-<name>`
   - Prevents name collisions when the same branch runs in both modes simultaneously
4. **Expo validation (`exp lint`) is mode-aware**:
   - Warns if `mode: synced` but `ttl` is set (Git owns expiry, field is ignored)
   - Warns if `mode: synced` but `trafficPercent` looks dynamic (ArgoCD owns the dial)
   - Prevents overlapping canary Ingress hostnames across dynamic experiments

## Capabilities

### New Capabilities

- `dual-mode-experiments`: Framework for declaring experiment deployments that can be managed by either ArgoCD (synced) or Expo (dynamic), selected via a `mode` field in the Helm values spec.
- `synced-mode`: Render experiments as plain Kubernetes objects (Deployment, Service, Ingress) for declarative sync via ArgoCD, with Expo validation but no live reconciliation.
- `dynamic-mode`: Render experiments as `Experiment` CRs for Expo to own and reconcile with live traffic dialing and TTL-based automatic cleanup.

### Modified Capabilities

- `experiment-crd`: No change to the CRD itself; the mode fork happens in Helm templating, not the resource schema.
- `experiment-controller-core`: Expo behavior unchanged; it still reconciles `Experiment` CRs the same way. No controller changes required.
