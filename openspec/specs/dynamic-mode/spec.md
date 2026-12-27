# dynamic-mode Specification

## Purpose
Renders experiments as `Experiment` CRs for Expo to own and reconcile with live traffic dialing and TTL-based automatic cleanup, independent of Git state.

## Requirements

### Requirement: Dynamic mode renders Experiment CRs

When an experiment has `mode: dynamic`, Helm MUST render an `Experiment` CR for Expo to reconcile. The CR carries all fields necessary for Expo to manage the experiment's lifecycle, traffic dial, and TTL.

#### Scenario: Dynamic Experiment CR is created
- **WHEN** an experiment has `mode: dynamic`, `name: checkout-v2`, and `branch: feature/checkout-v2`
- **THEN** an `Experiment` CR named `experiment-dyn-checkout-v2` is created with the branch, workloadType, traffic mode, and other spec fields
- **AND** Expo reconciles this CR and creates the underlying Deployment/Service/Ingress

#### Scenario: Dynamic mode respects all experiment fields
- **WHEN** an experiment has `mode: dynamic`, `traffic: split`, `trafficPercent: 10`, `ttl: "7d"`, and `config: {...}`
- **THEN** the `Experiment` CR is created with all fields preserved
- **AND** Expo owns the traffic dial, TTL expiration, and configuration

### Requirement: Dynamic mode enables live traffic dialing

For `mode: dynamic` experiments, the traffic dial (`trafficPercent`) is live and mutable at runtime, independent of Git. Users can patch the dial without committing to Git.

#### Scenario: Live traffic dial can be adjusted
- **WHEN** an experiment with `mode: dynamic` and `traffic: split` is running
- **THEN** `kubectl patch experiment experiment-dyn-<name> -p '{"spec":{"trafficPercent":25}}'` adjusts traffic within seconds
- **AND** no Git commit is required

#### Scenario: Traffic dial adjustment is reflected in status
- **WHEN** traffic is patched on a dynamic experiment
- **THEN** the `Experiment` CR status updates to show `trafficServing: "25%"` (or the new percentage)

### Requirement: Dynamic mode enables TTL-based automatic cleanup

For `mode: dynamic` experiments, the `ttl` field triggers automatic disablement and cleanup when the duration expires, independent of Git.

#### Scenario: TTL auto-disables experiment
- **WHEN** an experiment with `mode: dynamic` and `ttl: "24h"` is created
- **THEN** after 24 hours, Expo sets `status.phase: Disabled` and leaves `spec.enabled` unchanged
- **AND** all associated resources (Deployment, Service, Ingress, ConfigMap) are removed

#### Scenario: TTL does not trigger without being set
- **WHEN** an experiment has `mode: dynamic` but omits the `ttl` field
- **THEN** the experiment remains active indefinitely until manually disabled via Git or `kubectl patch`

### Requirement: Dynamic mode resources are owned by Expo

Resources created for `mode: dynamic` MUST be owned and managed by Expo. Only Expo reconciles these resources.

#### Scenario: Dynamic resources are labeled for Expo
- **WHEN** an experiment has `mode: dynamic`
- **THEN** the `Experiment` CR carries `app.kubernetes.io/managed-by: expo`
- **AND** ArgoCD and other controllers skip reconciliation of this resource

#### Scenario: Expo is the sole owner of dynamic resources
- **WHEN** an `Experiment` CR is created with `mode: dynamic`
- **THEN** Expo sets itself as the resource's owner via OwnerReference
- **AND** deletion of the `Experiment` CR triggers cleanup of all child resources

### Requirement: Dynamic mode enables config overrides

For `mode: dynamic` experiments, configuration overrides are stored in an experiment-specific ConfigMap, managed by Expo.

#### Scenario: Dynamic config is mounted into experiment pods
- **WHEN** an experiment has `mode: dynamic` and `config: { FEATURE_FLAG: "true" }`
- **THEN** Expo creates a ConfigMap named `experiment-dyn-<name>-config` with that data
- **AND** experiment pods mount it as environment variables or a volume

### Requirement: Dynamic mode enables baseline pod template copying

For `mode: dynamic` experiments, if `baselineSelector` is provided, Expo copies the pod template from production pods.

#### Scenario: Dynamic experiment uses production pod template
- **WHEN** an experiment has `mode: dynamic` and `baselineSelector: { app.kubernetes.io/name: my-app }`
- **THEN** Expo finds production pods matching that selector and copies their template to the experiment Deployment
- **AND** the experiment pod inherits the production container image, volumes, and configuration

### Requirement: Dynamic mode enables cluster targeting

For `mode: dynamic` experiments, `targetClusters` is respected: the experiment only reconciles on clusters in the list.

#### Scenario: Dynamic experiment runs only on target clusters
- **WHEN** an experiment has `mode: dynamic` and `targetClusters: [staging-eu, staging-us]`
- **THEN** Expo reconciles the experiment only on those clusters, even if the `Experiment` CR exists in etcd on all clusters
