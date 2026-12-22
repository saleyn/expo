# Design: Validation and Status Conditions

## Context

The Expo controller currently reconciles Experiment resources and manages underlying Deployments/StatefulSets, but provides limited diagnostic feedback to developers. See proposal.md for the motivation.

Today:
- Validation errors are caught during reconciliation, but reported inconsistently
- Status is sparse (phase only)
- Developers can't tell if the controller is running
- Cluster typos and naming mismatches produce silent failures

## Goals / Non-Goals

**Goals:**
- Early validation (admission webhook) catches errors before etcd storage
- Rich status conditions provide clear diagnostic signals
- Developers can troubleshoot without reading logs
- Distinct status conditions track each aspect of reconciliation (spec validity, resource creation, traffic routing)

**Non-Goals:**
- Automatic remediation of validation errors
- Complex retry logic or backoff strategies
- Validation of pod readiness probes or container health
- Changes to the Experiment CRD schema (validation is in webhook/controller, not spec changes)

## Decisions

### Decision 1: Implement validation in both admission webhook and controller

**Choice**: Validate in both places (fail fast at admission, re-validate during reconciliation)

**Rationale**: 
- Admission webhook catches mistakes immediately (better UX), so users don't discover errors minutes later
- Reconciliation-time validation is a safety net if the cluster list or configuration changes between admission and reconciliation
- Two layers prevent race conditions where config changes after admission but before reconciliation

**Alternatives Considered**:
- Only admission webhook: Misses validation errors that surface during reconciliation (e.g., baseline pod disappears)
- Only reconciliation: Delays feedback until pod starts, users think it's broken for minutes

### Decision 2: Use Kubernetes status conditions (not a custom status field)

**Choice**: Use standard Kubernetes `status.conditions[]` with `type`, `status`, `message`, `lastTransitionTime`

**Rationale**:
- Consistent with Kubernetes API conventions (Deployment, StatefulSet, Pod all use this pattern)
- Developers expect this format, tools like `kubectl describe` and `kube-state-metrics` understand it
- Allows aggregation: Ready = all prerequisites satisfied (kubectl waits for Ready=true)
- Each condition is independent (spec can be invalid but resources still created)

**Alternatives Considered**:
- Custom `status.diagnostics` object: Would require custom tooling to interpret
- Single `status.reason` string: Can't track multiple issues independently

### Decision 3: ControllerActive condition uses update timestamp

**Choice**: ControllerActive is true if the condition was updated within the last 60 seconds

**Rationale**:
- Reflects whether the controller is actively processing this CR
- Developers checking `kubectl describe` see if the condition is fresh
- No need for a separate heartbeat; every reconciliation touches the condition
- 60 seconds is long enough to avoid spurious "stale" signals on quiet clusters

**Alternatives Considered**:
- Separate "LastSeen" timestamp: Redundant with condition's lastTransitionTime
- 30 seconds: Too aggressive, may cause false positives on heavily loaded clusters

### Decision 4: Admission webhook validation includes cluster name checking

**Choice**: Admission webhook has access to the cluster list and validates targetClusters against it

**Rationale**:
- Cluster typos are caught immediately, not 60 seconds later during first reconciliation
- Cluster list is part of operator configuration, not runtime state; stable between admission and reconciliation

**Alternatives Considered**:
- Skip cluster validation at admission (too late, error buried in reconciliation)
- Hardcode cluster list in webhook: Inflexible; would need webhook restart to add clusters

**Implementation Detail**: The webhook's cluster list will be provided via ConfigMap or webhook configuration; documented in deployment guide.

### Decision 5: Baseline pod validation fails fast, doesn't retry

**Choice**: If baselineSelector matches 0 pods, reconciliation fails immediately with SpecValid=false

**Rationale**:
- Tells developer to either fix the selector or wait for the production pods to start
- Avoids thrashing: without baseline, the template would be minimal default anyway (not useful)
- Developers should ensure production is running before starting experiments

**Alternatives Considered**:
- Retry every 5 seconds until a pod appears: Can hide configuration errors; developers would wait indefinitely
- Use minimal default template if no pods match: Defeats the purpose of baselineSelector

## Risks / Trade-offs

**[Risk] Admission webhook becomes a bottleneck**
→ **Mitigation**: Webhook is best-effort; it validates syntax/format but not global state (cluster existence is validated, but quota is not). Keep it fast.

**[Risk] Status conditions add operational overhead**
→ **Mitigation**: Conditions are built into Kubernetes; we're not inventing new state. The cost is negligible (a few KB per CR).

**[Risk] Developers misinterpret condition semantics**
→ **Mitigation**: Each condition's message is specific ("cannot create Ingress: ..."). Design guide documents what each condition means. kubectl describe surfaces the messages automatically.

**[Risk] Cluster list in admission webhook gets out of sync**
→ **Mitigation**: Cluster list is sourced from configuration that the operator controls and updates. This is documented as a prerequisite for the webhook to work correctly.

## Migration Plan

**Phase 1 (Backwards Compatible):**
- Add status conditions to the controller; existing code that ignores them keeps working
- Admission webhook validates new experiments; existing resources already in etcd are not affected
- No breaking changes to Experiment spec or API

**Phase 2 (Gradual Rollout):**
- Webhook is enabled by default but can be skipped (for testing)
- Developers gradually adopt the new status conditions (tools like kubectl watch work immediately)
- No deployment flag needed; it's standard k8s webhooks

**Rollback Strategy:**
- If admission webhook causes issues, disable it without restarting controller
- Status conditions are purely informational; ignoring them doesn't break anything
- No data migration required

## Open Questions

None. The design is well-scoped and can be implemented without further clarification.

