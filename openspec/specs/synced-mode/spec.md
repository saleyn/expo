# synced-mode Specification

## Purpose
Renders experiments as plain Kubernetes objects (Deployment, Service, Ingress) for declarative sync via ArgoCD, with Expo validation but no live controller reconciliation.

## Requirements

### Requirement: Synced mode renders plain Kubernetes objects

When an experiment has `mode: synced`, Helm MUST render a standard Deployment (or StatefulSet) alongside Service and Ingress resources, without creating an `Experiment` CR. These objects are intended to be managed by ArgoCD or another declarative sync tool.

#### Scenario: Synced Deployment is rendered
- **WHEN** an experiment has `mode: synced`, `workloadType: Deployment`, and `name: checkout-v2`
- **THEN** a Deployment named `experiment-syn-checkout-v2` is rendered with replicas, container image, and labels from the spec
- **AND** no `Experiment` CR is created

#### Scenario: Synced StatefulSet is rendered
- **WHEN** an experiment has `mode: synced`, `workloadType: StatefulSet`, and `name: payment-state`
- **THEN** a StatefulSet named `experiment-syn-payment-state` is rendered with ordinal pod naming and replicas from the spec
- **AND** its `serviceName` is a rendered headless Service named `experiment-syn-payment-state-headless`

### Requirement: Synced mode does not create Experiment CRs

No `Experiment` CR MUST be created for `mode: synced` experiments. Expo does not reconcile or manage synced-mode experiments.

#### Scenario: No Experiment CR is created for synced experiments
- **WHEN** an experiment has `mode: synced`
- **THEN** `kubectl get experiments` does not list a resource for this experiment
- **AND** Expo's controller ignores it

### Requirement: Synced mode respects traffic configuration

For `mode: synced`, Helm MUST render Service and Ingress resources based on the `traffic` field, following the same rules as dynamic mode (none, split, all), but as plain Kubernetes objects rather than Expo-reconciled resources.

#### Scenario: Synced split mode renders canary Ingress
- **WHEN** an experiment has `mode: synced`, `traffic: split`, `trafficPercent: 10`, and `host: api.example.com`
- **THEN** an Ingress named `experiment-syn-<name>-canary` is rendered with NGINX canary annotations and weight set to 10

#### Scenario: Synced none mode renders no extra Service
- **WHEN** an experiment has `mode: synced` and `traffic: none` (or unspecified)
- **THEN** only the Deployment is rendered, no Service or Ingress

#### Scenario: Synced all mode renders Service with matching labels
- **WHEN** an experiment has `mode: synced` and `traffic: all`
- **THEN** a Service is rendered that selects experiment pods by label, adding them to the shared endpoint pool

### Requirement: Synced mode resources carry ownership labels

Resources created for `mode: synced` MUST carry labels indicating they are managed by ArgoCD (or another declarative tool), not by Expo.

#### Scenario: Synced resources are labeled for ArgoCD
- **WHEN** an experiment has `mode: synced`
- **THEN** rendered resources carry `app.kubernetes.io/managed-by: argocd`
- **AND** Expo's controller checks this label and skips reconciliation

### Requirement: TTL and dynamic dial are not applicable in synced mode

Fields like `ttl` and runtime traffic adjustments are ignored in `mode: synced` because Git is the source of truth and ArgoCD owns the lifecycle.

#### Scenario: TTL is ignored in synced mode
- **WHEN** an experiment has `mode: synced` and `ttl: "7d"`
- **THEN** the TTL field is not rendered into the Deployment
- **AND** cleanup is managed by Git (delete the spec or disable it)

#### Scenario: Traffic dial is managed by Git in synced mode
- **WHEN** an experiment has `mode: synced` and running in ArgoCD
- **THEN** adjusting traffic requires editing the Helm values in Git and syncing, not running `kubectl patch`
