# Design

## Context

This controller implements the experimentation-pod pattern described in the
referenced article: running experimental code alongside production in separate
Deployments or StatefulSets, with an optional traffic dial to route a controlled
percentage of user traffic. The goal is to let teams test risky branches under
real production load without affecting all users.

The implementation must:
- Support both Deployments and StatefulSets from day one
- Prevent common pitfalls: orphaned resources, conflicting canaries, forgotten
  experiments
- Provide a declarative Kubernetes-native API (CRD) instead of requiring Helm
  templating
- Handle automatic cleanup via TTL so experiments do not accumulate

## Goals / Non-Goals

**Goals:**
- Provide a CRD and controller that manage the full experiment lifecycle
  (creation, reconciliation, cleanup)
- Support Deployments and StatefulSets with appropriate pod naming and identity
  handling
- Implement three traffic modes: `none` (default, isolated), `split` (manual
  canary), `all` (shared pool)
- Automatically disable and clean up experiments when TTL expires
- Validate cluster targeting, prevent duplicate canaries on the same host, and
  report clear errors
- Create no orphaned resources: all experiment-related resources are gated by
  the same reconciliation condition

**Non-Goals:**
- Automated metric analysis and rollback (Argo Rollouts handles this better)
- Service mesh integration (VirtualService, HTTPRoute support is deferred)
- Persistent volume management for StatefulSets (experiments use ephemeral or
  staging PVCs only)
- Multi-tenancy isolation or RBAC (relies on Kubernetes namespace isolation)
- Support for traffic splitting to multiple experiments on the same host (only
  one canary per host at a time)

## Decisions

### 1. Programming Language: Go

**Decision**: Implement the controller in Go using kubebuilder.

**Rationale**: Go is the standard for Kubernetes operators and controllers.
Kubebuilder provides scaffolding, reconciliation loops, and CRD generation out
of the box. This ensures the controller is idiomatic and maintainable for teams
familiar with Kubernetes tooling.

**Alternatives Considered:**
- Python (Kopf, Kubernetes client): Slower startup, higher resource overhead for
  a production controller.
- Java (fabric8 operator sdk): Heavier memory footprint, unnecessary for this
  use case.
- Chose Go for performance, ecosystem maturity, and standard practice.

### 2. CRD Schema Design

**Decision**: Use a single `Experiment` CRD with all configuration in one spec.
Required fields: `branch`, `workloadType`. Optional fields with sensible
defaults: `replicas` (1), `traffic` (`none`), `trafficPercent` (10), `ttl`
(unlimited), `targetClusters` (all).

**Rationale**: A unified schema is simpler than split CRDs for each workload
type. Defaults follow the article's principle: start safe (`traffic: none`,
small replica counts) and opt into risk.

**Alternatives Considered:**
- Separate CRDs per workload type (Deployment vs StatefulSet): More explicit but
  duplicates fields.
- Separate "Config" CRD for per-experiment configuration: Adds indirection;
  unnecessary for this scope.
- Chosen unified schema for clarity and ease of use.

### 3. Image Derivation Convention

**Decision**: If `image` is omitted, derive it from `branch` using convention:
`<registry>:<branch-with-slashes-as-dashes>`. Example: branch
`feature/checkout-v2` → image `ghcr.io/org/app:feature-checkout-v2`.

**Rationale**: Matches the article's pattern and reduces verbosity; most CI/CD
systems already build branch-tagged images.

**Alternatives Considered:**
- Require explicit image: More explicit but verbose.
- Derive from commit SHA: Less intuitive for users.
- Chosen convention-based derivation with optional override for explicit
  control.

### 4. Controller Architecture

**Decision**: Single controller using kubebuilder's `Reconciler` pattern. The
controller watches `Experiment` resources and derives/reconciles Deployment,
StatefulSet, ConfigMap, Service, and Ingress objects in response.

**Rationale**: Kubebuilder's reconciliation model is well-tested and handles
retries, backoff, and eventual consistency. A single controller simplifies
debugging and resource management.

**Alternatives Considered:**
- Separate controllers per resource type: More complex coordination, potential
  race conditions.
- Helm-based resource generation: Defeats the purpose of a native Kubernetes
  controller.
- Chosen single reconciler for simplicity and robustness.

### 5. ConfigMap Mounting Strategy

**Decision**: Experiment ConfigMaps are created separately from the workload.
Pods mount both production and experiment ConfigMaps (if present). An optional
init container merges them, with experiment values winning (copied second).

**Rationale**: This allows experiments to override specific keys while
inheriting production defaults, avoiding duplication and config drift.

**Alternatives Considered:**
- Replace entire ConfigMap for experiments: Simpler but requires duplicating all
  production values.
- Inject as environment variables directly: Less flexible for large
  configurations.
- Chosen merge approach to balance simplicity and flexibility.

### 6. Traffic Mode Implementation

**Decision:**
- `none`: Experiment pods labeled `experiment: "true"` are excluded from
  production Service selectors.
- `split`: Create a separate Service for experiment pods and a canary Ingress
  with NGINX annotations (`nginx.ingress.kubernetes.io/canary: "true"`,
  `canary-weight`).
- `all`: Add `experiment: "true"` label to production Service selector so
  experiment pods are included.

**Rationale:** Leverages existing Ingress controller features (NGINX canary is
standard). Service label selectors are straightforward and reliable. No
dependency on service mesh.

**Alternatives Considered:**
- Use service mesh VirtualService for all traffic routing: Adds dependency,
  deferred to later phase.
- Use Kubernetes NetworkPolicy for traffic control: Insufficient for weighted
  routing.
- Chosen label-based selection + Ingress canary for now.

### 7. TTL and Automatic Cleanup

**Decision**: Track experiment creation time in controller; use a timer/webhook
to automatically set `enabled: false` when TTL expires. Experiment resources are
deleted when `enabled: false` during reconciliation (via gating condition). No
use of Kubernetes TTL field (alpha/beta in many versions).

**Rationale**: Avoids API version dependencies and works uniformly across all
Kubernetes versions. The gating condition ensures clean removal of all
associated resources.

**Alternatives Considered:**
- Use Kubernetes `.spec.ttlSecondsAfterFinished` (only for Job/Pod, not
  workloads): Insufficient.
- Garbage collection with owner references: Harder to control when cleanup
  occurs.
- Chosen timer-based approach for predictability.

### 8. Workload Template Source

**Decision**: If `baselineSelector` is provided, the controller reads production
pods matching that selector and copies their pod template spec to the experiment
workload. This includes resource requests/limits, volume mounts, sidecars, etc.
If no selector, use a minimal default template.

**Rationale**: Ensures experiments run on the same infrastructure and
configuration as production, reducing false-negatives from infrastructure
differences.

**Alternatives Considered:**
- Require explicit pod template in Experiment spec: Verbose and duplicates
  production template.
- Always use minimal default: May hide infrastructure-specific issues.
- Chosen selector-based copy for parity.

### 9. Conflict Detection: Single Canary Per Host

**Decision**: When reconciling an Experiment with `traffic: split`, the
controller queries existing Ingresses for canary rules on the same host. If a
conflicting canary exists (from another experiment), mark the new experiment as
`Failed` and do not create its Ingress.

**Rationale**: Ingress controllers (NGINX, etc.) support only one canary rule
per host. Detecting this early prevents subtle traffic routing bugs and silent
failures.

**Alternatives Considered:**
- Allow multiple canaries and document the limitation: Risk of user confusion.
- Use service mesh to avoid Ingress limits: Deferred to later phase.
- Chosen early detection and clear error reporting.

### 10. Cluster Targeting: Stateless Controller

**Decision**: Each controller instance is deployed on one cluster. The
`targetClusters` field filters which clusters reconcile an experiment. The
controller reads cluster identity from an environment variable or ConfigMap and
skips experiments whose `targetClusters` does not include it.

**Rationale**: Avoids cross-cluster coordination. Each cluster's controller
independently decides whether to reconcile an experiment.

**Alternatives Considered:**
- Central coordinator controller: Complexity and single point of failure.
- Use Kubernetes resource quota or namespaces for isolation: Too coarse-grained.
- Chosen per-cluster filtering for simplicity.

### 11. StatefulSet Naming and Identity

**Decision**: Experiment StatefulSets are named `experiment-<name>` and use
ordinal pod naming: `experiment-<name>-0`, `experiment-<name>-1`, etc. Each gets
a separate PVC if using persistent volumes (via volumeClaimTemplates).

**Rationale**: Preserves StatefulSet guarantees (stable identity, ordered
startup). Separate PVCs isolate experiments from production state.

**Alternatives Considered:**
- Use Deployment-like naming: Loses StatefulSet semantics.
- Share PVCs with production: Violates isolation principle.
- Chosen standard StatefulSet patterns.

## Developer Experience and Usage Patterns

### Recommended Workflow: Git-Based Experiment Management

**Primary pattern**: Developers store `Experiment` resources in an
`experiments/` directory in the application repo (following the article's
pattern), then deploy via GitOps (ArgoCD, Flux) or kubectl.

**Directory structure:**
```
my-app/
├── experiments/
│   ├── config/
│   │   └── defaults.yaml           # Shared defaults (registry, baseline selector, etc.)
│   ├── checkout-v2.yaml            # Individual experiments (can be one per file or grouped)
│   ├── payment-retry.yaml
│   └── performance-tests.yaml
├── src/
└── ...
```

**experiments/config/defaults.yaml** contains defaults applied to all experiments:
```yaml
# Shared across all experiments in this repo
registry: ghcr.io/myorg/my-app
containerPort: 8080
baselineSelector:
  app.kubernetes.io/name: my-app
targetClusters:
  - staging-eu
  - staging-us
```

**Individual experiment files** override or extend globals:
```yaml
apiVersion: experimental.k8s.io/v1
kind: Experiment
metadata:
  name: feature-checkout-v2
  namespace: production
spec:
  branch: feature/checkout-v2        # Must match git branch name
  replicas: 2
  workloadType: Deployment
  traffic: none                        # Start safe, escalate if needed
  ttl: 7d                              # Auto-cleanup after 7 days
  config:
    FEATURE_CHECKOUT_V2: "true"
```

### Deployment Options

1. **GitOps (Recommended for teams)**: Store experiments/ in git, use
   ArgoCD/Flux to auto-sync to cluster. Provides audit trail, review workflow,
   and rollback.
2. **Direct kubectl**: For quick testing, `kubectl apply -f
   experiments/my-feature.yaml`.
3. **Pipeline integration**: CI/CD validates experiment specs on PR, deploys on
   merge to experiments/ directory.

### Naming and Git Integration

**Branch name ↔ Experiment name mapping:**
- Git branch: `feature/checkout-v2` → Experiment spec.branch:
  `feature/checkout-v2`
- Experiment pod names derive from experiment name:
  `experiment-feature-checkout-v2-{pod-id}`
- Git webhook matches branch names to experiments for auto-cleanup

**Branch naming convention** (suggested, not enforced):
- Use `feature/`, `bugfix/`, `experiment/` prefixes to distinguish experiment
  branches from release branches
- Experiment namespace and name should reflect the branch name (lowercase,
  dashes for slashes)

### Configuration Management

**Three-layer config approach:**
1. **Production defaults** (in ConfigMap): Standard production configuration
2. **Experiment overrides** (in Experiment spec.config): Additional or changed
   values
3. **Merged result** (in experiment pod): Production config + experiment
   overrides

Teams can configure via:
- `spec.config` for simple key-value overrides
- Separate ConfigMap mounted alongside production ConfigMap (for complex
  configs)
- Feature flags in production code to gate experiment-specific behavior

### Typical Developer Workflow

1. **Create branch**: `git checkout -b feature/my-feature`
2. **Create experiment spec**: Add `experiments/my-feature.yaml` to repo with
   `traffic: none`
3. **Commit and push**: `git push origin feature/my-feature`
4. **GitOps deploys**: ArgoCD/Flux syncs experiment to cluster (or manual
   `kubectl apply`)
5. **Validate**: View logs, metrics; check pod status
6. **Escalate traffic (optional)**: Patch experiment to `traffic: split` if
   warranted
7. **Cleanup**: Delete branch → webhook auto-disables experiment →
   TTL/controller removes resources

### Team Ownership and File Organization

**Single file per feature team** (or feature epic):
```
experiments/
├── config/
│   └── defaults.yaml         # Shared defaults
├── payments-team.yaml        # All payment experiments
├── checkout-team.yaml        # All checkout experiments
└── performance-tasks.yaml    # Cross-team perf testing
```

**Benefits**: One team owns one file, no merge conflicts between teams, clear
ownership in git blame, easy file-level RBAC if needed.

**Alternative: Flat directory** (for smaller teams):
```
experiments/
├── config/
│   └── defaults.yaml
├── feature-checkout-v2.yaml
├── feature-payment-idempotency.yaml
└── ...
```

### Transition from Article's Helm Pattern

The article describes Helm templating with the directory pattern. The native
controller preserves the directory structure and naming conventions but
eliminates Helm complexity:

| Aspect | Article (Helm) | Native Controller |
|--------|---|---|
| **Define experiments** | Helm values in experiments/*.yaml | Experiment CRDs in experiments/*.yaml |
| **Deploy** | `helm upgrade` watches experiments/ | GitOps or kubectl watches experiments/ |
| **Validation** | Helm template validation | CRD schema validation |
| **Cleanup** | Helm reconciliation (enabled: false) | Controller reconciliation (enabled: false) + TTL |
| **Templating** | Helm templates required | Direct YAML, no templating |

### CLI-First, UI Deferred

**Decision**: Provide a CLI tool (`exp` command) for experiment management. No web UI in phase 1.

**Rationale**: The target users are developers comfortable with CLIs and git workflows. The article emphasizes simplicity and "boring infrastructure." Developers already use `kubectl` and terminal-based tools. A CLI integrates naturally with git workflows and scripts. A web dashboard adds operational complexity without solving a critical problem for phase 1 users.

**Future enhancement**: A read-only web dashboard (showing running experiments, status, traffic modes, TTL) could be added in phase 2 for stakeholder visibility and team leads who want centralized monitoring. This could be a simple service or integrated into existing monitoring tools (Grafana, Kubernetes dashboards).

### Open Questions for Implementation

1. **Defaults file format**: Should defaults.yaml be raw Kubernetes YAML or a
   custom format? (Answer: Raw YAML, only fields that map to CRD spec defaults)
2. **Quick-start template**: Should we provide a boilerplate experiments/
   directory structure? (Yes, include in documentation)
3. **CLI distribution**: How should the `exp` CLI be distributed (GitHub releases, 
   package managers, container image)? (Deferred—answered during deployment task)

## Risks / Trade-offs

| Risk | Mitigation |
|------|-----------|
| **Clock skew across clusters** (affects TTL precision) | Monitor clock drift via controller logs; allow TTL to vary by ±5% internally. Document that TTL is approximate. |
| **Ingress controller variability** (NGINX canary syntax differs, others may not support) | Detect canary support at startup; fail early if Ingress controller does not support required annotations. Document supported controllers. |
| **Resource starvation** (runaway experiment pods consume cluster quota) | Use ResourceQuota on namespace or Pod Disruption Budgets. Document best practices. Left to cluster admin configuration. |
| **Stateful experiment data pollution** (experiment writes to shared database) | Rely on feature flags and staging databases; not solved by controller. Educate teams upfront. |
| **Orphaned resources during controller crash** (partial reconciliation) | Use Kubernetes finalizers and owner references to ensure cleanup. Test crash scenarios. |
| **High cardinality of experiments** (many simultaneous experiments slow controller) | Use efficient caching and leader election if multi-replica. Start with single-replica controller; scale if needed. |

## Open Questions

1. **Initial rollout strategy**: Should the controller start in one staging
   cluster or all clusters simultaneously? (Deferrable - answered during
   deployment planning.)
2. **Metrics and observability**: Which metrics (reconciliation latency, failed
   experiments, etc.) should be exported? (Deferrable - addressed in
   observability task.)
3. **Helm chart or static manifests**: How is the controller deployed?
   (Deferrable - implementation detail for deployment task.)
4. **Multi-replica controller**: Does the initial version support multiple
   controller replicas with leader election? (Deferrable - scaling task.)
