# dual-mode-experiments Specification

## Purpose
Enables a single Helm experiment values file to be used by both ArgoCD (via synced mode) and Expo (via dynamic mode), where the `mode` field determines which controller owns the resulting resources and what lifecycle capabilities are available.

## Requirements

### Requirement: Experiment spec includes a `mode` field

An experiment in the Helm values spec MUST include a `mode` field (required, enum: `synced` or `dynamic`). This field determines which controller will manage the resulting resources.

#### Scenario: Mode field is present and valid
- **WHEN** an experiment spec declares `mode: synced` or `mode: dynamic`
- **THEN** the Helm template accepts it and routes to the appropriate rendering logic

#### Scenario: Mode field is required
- **WHEN** an experiment spec omits the `mode` field
- **THEN** validation fails with a clear message indicating `mode` is required

### Requirement: Pod naming differs by mode

Experiment pods use different name prefixes based on `mode` to prevent collisions and enable at-a-glance identification:
- `mode: synced` pods use the prefix `experiment-syn-<experiment-name>`
- `mode: dynamic` pods use the prefix `experiment-dyn-<experiment-name>`

#### Scenario: Synced mode uses experiment-syn- prefix
- **WHEN** an experiment with `mode: synced` and `name: checkout-v2` is rendered
- **THEN** the resulting Deployment is named `experiment-syn-checkout-v2`

#### Scenario: Dynamic mode uses experiment-dyn- prefix
- **WHEN** an experiment with `mode: dynamic` and `name: payment-retry` is rendered
- **THEN** the resulting `Experiment` CR is named `experiment-dyn-payment-retry`

#### Scenario: Same branch can run in both modes simultaneously
- **WHEN** the same `branch: feature/checkout-v2` is declared twice with `mode: synced` and `mode: dynamic`
- **THEN** both pods coexist with distinct names: `experiment-syn-checkout-v2-*` and `experiment-dyn-checkout-v2-*`

### Requirement: Helm routing forks on mode

Helm templating MUST fork the rendering logic based on the `mode` field. Each mode produces a different set of Kubernetes resources.

#### Scenario: Synced mode produces plain Kubernetes objects
- **WHEN** an experiment has `mode: synced`
- **THEN** Helm renders a plain Deployment, Service, and (if traffic mode requires) Ingress, without creating an `Experiment` CR

#### Scenario: Dynamic mode produces Experiment CRs
- **WHEN** an experiment has `mode: dynamic`
- **THEN** Helm renders an `Experiment` CR with the specified traffic mode, TTL, and configuration

### Requirement: Mode determines resource ownership and lifecycle

The `mode` field determines which controller owns the resulting resources and what capabilities are available during their lifecycle.

#### Scenario: Synced mode resources are owned by ArgoCD
- **WHEN** an experiment has `mode: synced`
- **THEN** the rendered Kubernetes objects carry labels indicating ArgoCD ownership (e.g., `app.kubernetes.io/managed-by: argocd`)
- **AND** Expo does not reconcile or patch these resources

#### Scenario: Dynamic mode resources are owned by Expo
- **WHEN** an experiment has `mode: dynamic`
- **THEN** the rendered `Experiment` CR is owned by Expo
- **AND** Expo reconciles the CR and owns the traffic dial and TTL expiration

### Requirement: Validation is mode-aware

Client-side validation (`exp lint`, `exp create --dry-run`) MUST be aware of the mode and issue warnings when fields are set that only apply to the other mode.

#### Scenario: Synced mode warns about dynamic-only fields
- **WHEN** validating an experiment with `mode: synced` but `ttl: "7d"` or dynamic `trafficPercent`
- **THEN** validation warns that these fields are ignored in synced mode (Git owns expiry and dial)

#### Scenario: Dynamic mode warns about synced-only fields
- **WHEN** validating an experiment with `mode: dynamic` but `traffic: synced`
- **THEN** validation accepts it (no invalid combination) or warns if applicable

#### Scenario: Mode is validated
- **WHEN** validating an experiment with an invalid `mode` value
- **THEN** validation fails with an error message listing allowed values (`synced`, `dynamic`)
