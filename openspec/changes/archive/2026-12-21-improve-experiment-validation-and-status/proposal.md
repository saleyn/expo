# Proposal

## Why

Currently, when developers apply Experiment CRs without understanding the cluster setup (Expo installed? GitOps installed? Cluster targeted correctly?), they get silent failures. A CR sits unreconciled with no feedback. Validation catches some errors early, but status reporting is sparse—developers can't easily tell if the controller is running, if their spec is valid, or why resources aren't being created. This makes debugging frustrating and masks operator setup issues. Adding explicit validation and comprehensive status conditions solves this by giving immediate feedback and clear diagnostic signals.

## What Changes

**Validation (Admission & Reconciliation):**
- Reject Experiment CRs that don't follow the `experiment-dyn-*` naming convention at admission time
- Validate cluster targeting against a known list of cluster names; reject if cluster not found
- Validate baseline pod selection when `baselineSelector` is specified; reject if no matching pods exist
- Pre-validate traffic mode prerequisites (e.g., require `host` field for split/all modes) at admission time

**Status Conditions:**
- Add `ControllerActive` condition to signal whether the controller is running and processing this CR
- Add `SpecValid` condition to report validation errors with detailed messages (e.g., "invalid traffic mode: 'drift'", "cluster 'us-west-99' not found")
- Add `ResourcesCreated` condition to track Deployment/StatefulSet creation status
- Add `TrafficRouted` condition to track Service/Ingress creation (when needed)
- Add `Ready` condition as the aggregate "all good" signal

**CLI Tool:**
- Enhance `exp lint` to validate naming convention, traffic mode, cluster names, and required fields without cluster access

## Capabilities

### New Capabilities

(None. This is a refinement of existing capabilities.)

### Modified Capabilities

- `experiment-controller-core`: Add validation requirements (naming convention, cluster targeting, baseline pod validation) and status condition requirements to provide clear diagnostic feedback during reconciliation.

## Impact

**Code:**
- Controller reconciliation loop: Add validation logic and status condition updates
- CRD webhook: Add admission-time validation for naming convention, traffic mode prerequisites
- CLI tool (`exp lint`): Enhance static validation

**Behavior:**
- Developers get immediate feedback (validation errors) instead of silent failures
- Status conditions provide clear diagnostics for troubleshooting
- Clusters with incomplete setups (Expo not running, wrong cluster name) are caught early

**Compatibility:**
- No breaking changes to existing API or Experiment spec
- New status conditions are additive; existing status fields preserved
- Validation is strict but follows documented patterns (naming convention, cluster list)

