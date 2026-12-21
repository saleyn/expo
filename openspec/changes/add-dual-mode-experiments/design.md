# Design

## Context

The article "How to Test Risky Feature Branches in Production Without Breaking Everything" describes two approaches:

1. **Helm + ArgoCD** (synced): Experiments live in Git, ArgoCD syncs them declaratively. Audit trail and GitOps compliance are strong. The traffic dial is static (requires a commit) and TTL cleanup is manual or requires a separate controller.

2. **Expo** (dynamic): Experiments run as `Experiment` CRs that Expo reconciles. The traffic dial is live (`kubectl patch`) and TTL is built-in. The tradeoff: imperatives mutation and no Git source-of-truth.

The README's "Expo vs. Helm and Argo CD" section identifies the core conflict: if both ArgoCD and Expo manage the same resource, ArgoCD's self-heal reverts Expo's patches, and the two engines fight over ownership. This is the "drift trap."

The proposed solution (Architecture B) cleanly separates ownership at the source: the input file (Helm values) declares a `mode` field, and Helm routes to one of two separate rendering paths. Only ArgoCD sees synced-mode outputs, only Expo sees dynamic-mode outputs. No resource is ever claimed by both.

## Goals / Non-Goals

**Goals:**
- Allow a single Helm experiment values file (the `experiments/` directory) to serve both ArgoCD and Expo workflows via a `mode` field
- Eliminate the ownership ambiguity that creates the drift trap
- Enable teams to run the same branch in both modes simultaneously (e.g., `experiment-syn-checkout-v2` via ArgoCD, `experiment-dyn-checkout-v2` via Expo) without collision or confusion
- Keep validation logic unified: `exp lint` checks both modes against the same field constraints
- Use naming prefixes (`experiment-syn-` and `experiment-dyn-`) as a cheap secondary guard against mis-configuration

**Non-Goals:**
- Modify ArgoCD or Expo themselves; this is a Helm templating and validation layer
- Create a third workflow or hybrid mode (the two are intentionally separate)
- Support mode transitions without deleting and recreating resources (a promotion story is future work)
- Handle outbound blast radius concerns (databases, external APIs); those remain the application's responsibility via feature flags or staging resources

## Decisions

### Decision 1: Architecture B — Route to two engines, never mix ownership

**Rationale:** A single `Experiment` CR with a mode field (Architecture A) reintroduces the drift war by allowing two controllers to claim the same resource's children. Architecture B avoids this entirely: the input file branches on mode, Helm renders different outputs, and only one controller ever sees a given resource.

**Consequence:** The shared input is a Helm-values spec entry (the `experiments/` directory), not the `Experiment` CRD. The CRD is one of Helm's outputs. This is cleaner conceptually and prevents ownership ambiguity.

### Decision 2: Mode field in Helm values determines the fork

**Rationale:** A required `mode: synced | dynamic` field in each experiment entry makes the choice explicit and validates early. Helm templates use this field to select which rendering path to follow.

**Consequence:** Existing experiment YAML files must be updated to add the `mode` field (or accept a default, TBD per tasks). This is a breaking change to the values schema.

### Decision 3: Use `experiment-syn-` and `experiment-dyn-` prefixes

**Rationale:** Distinct prefixes (rather than `experiment-` and `canary-`) keep both modes under a unified namespace, enable instant visual triage, prevent collisions when the same branch runs in both modes, and provide a cheap regex-based guard.

**Consequence:** A second layer of name-to-mode mapping (spec declares `mode`, pod name declares `mode`). This redundancy is intentional and defensive.

### Decision 4: Validation is mode-aware

**Rationale:** Fields like `ttl` and runtime `trafficPercent` are only meaningful in dynamic mode (Expo owns them); synced mode should warn if they're set, since Git owns expiry and dial there. This prevents silent misconfiguration.

**Consequence:** `exp lint` grows a mode-awareness layer that checks for mode-incompatible field combinations.

### Decision 5: Ownership is signaled via labels and resource schema

**Rationale:** ArgoCD owns synced-mode resources (plain Kubernetes objects); Expo owns dynamic-mode resources (`Experiment` CRs). The two sets never overlap. Expo's reconcile loop can safely skip resources it doesn't own by checking `metadata.kind` (synced pods are `Deployment`, not `Experiment`) and optionally label checks (`app.kubernetes.io/managed-by: argocd`).

**Consequence:** No controller changes required to Expo or ArgoCD; they already respect resource kinds and optional labels.

## Risks / Trade-offs

**Risk 1: Helm template complexity**
Branching on mode makes the template more complex. Mitigation: use clear conditionals and document the fork logic; test both paths in CI.

**Risk 2: Coordination breakage**
If ArgoCD syncs a synced-mode experiment but Expo's lint accidentally treats it as an `Experiment` CR, validation may fail or mislead. Mitigation: `exp lint` checks the input file (Helm values), not the rendered outputs; it validates per-mode.

**Risk 3: Naming collisions if prefix rules aren't enforced**
If Helm mistakenly renders an `experiment-syn-*` pod when mode is dynamic (or vice versa), both engines might try to reconcile it. Mitigation: prefix is part of the template logic, not user input; CI can validate that rendered resources match their mode's prefix.

**Risk 4: Promotion (mode transitions) is not yet supported**
A team may want to move a successful dynamic experiment to synced (or vice versa) for promotion. This change does not handle that; it requires explicit delete-and-recreate or a separate promotion feature. Mitigation: document as future work; for now, teams manage promotion manually.

**Risk 5: GitOps vs dynamic control creates a cultural question**
Teams must choose which mode per experiment, and switching requires deliberate action. This is a feature (explicit ownership) but can feel like friction. Mitigation: clear documentation and examples showing when each mode suits.

## Implementation Sketch

1. **Helm templates** (`templates/experiment.yaml` or similar):
   - Read `mode` from values
   - If `mode: synced`: render `Deployment` / `Service` / `Ingress` with `experiment-syn-` prefix, label `app.kubernetes.io/managed-by: argocd`
   - If `mode: dynamic`: render `Experiment` CR with `experiment-dyn-` prefix, label `app.kubernetes.io/managed-by: expo`

2. **CLI validation** (`cmd/exp/cmd/lint.go`):
   - Parse `mode` from experiment YAML
   - If `mode: synced` and `ttl` is set, warn
   - If `mode: synced` and `trafficPercent` is non-default, warn
   - If `mode: dynamic`, validate as today (no changes)

3. **Expo controller** (`internal/controller/experiment_controller.go`):
   - No changes required; skip resources not matching kind `Experiment` (they're already plain Deployments)
   - Optionally add an early-exit check on label `app.kubernetes.io/managed-by: argocd` for clarity

4. **CI validation**:
   - Render both synced and dynamic paths in test
   - Verify synced outputs carry the correct prefix and labels
   - Verify dynamic outputs are `Experiment` CRs with the correct prefix
