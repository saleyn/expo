## REMOVED Requirements

### Requirement: Synced mode respects traffic configuration

Replaced by the `none` and `split` requirement below, because `traffic: all` is
removed.

## ADDED Requirements

### Requirement: Synced mode respects none and split traffic

For `mode: synced`, Helm MUST render Service and Ingress resources based on the `traffic` field, following the same rules as dynamic mode (`none` and `split`), but as plain Kubernetes objects rather than Expo-reconciled resources.

#### Scenario: Synced split mode renders canary Ingress
- **WHEN** an experiment has `mode: synced`, `traffic: split`, `trafficPercent: 10`, and `host: api.example.com`
- **THEN** an Ingress named `experiment-syn-<name>-canary` is rendered with NGINX canary annotations and weight set to 10

#### Scenario: Synced none mode renders no extra Service
- **WHEN** an experiment has `mode: synced` and `traffic: none` (or unspecified)
- **THEN** only the Deployment is rendered, no Service or Ingress

#### Scenario: Synced mode rejects traffic all
- **WHEN** an experiment has `mode: synced` and `traffic: all`
- **THEN** rendering fails with an error that names `none` and `split` as the valid traffic values
