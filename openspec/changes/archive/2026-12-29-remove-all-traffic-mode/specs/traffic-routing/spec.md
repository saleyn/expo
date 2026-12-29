## REMOVED Requirements

### Requirement: Traffic mode `all` (shared Service pool)

`traffic: all` is removed. Experiment pods no longer join a production Service
endpoint pool, so no share of user traffic depends on replica counts.

## MODIFIED Requirements

### Requirement: Traffic modes require readiness probes to match

Experiment pods MUST pass the same readiness probe as production pods before
receiving traffic (in `split` mode). If an experiment pod fails the readiness
probe, it is removed from the canary Ingress endpoint pool.

#### Scenario: Experiment pod must pass readiness probe to receive traffic
- **WHEN** an Experiment with `traffic: split` is created
- **THEN** the experiment pod is not added to the canary Ingress endpoints until
  it passes the readiness probe

#### Scenario: Failed probe removes experiment from routing
- **WHEN** an experiment pod's readiness probe fails
- **THEN** it is removed from the canary Ingress endpoints within the probe
  grace period

### Requirement: Outbound traffic from experiment pods is unrestricted

Experiment pods MAY call databases, queues, and external APIs. The traffic modes
control inbound user traffic only, not outbound connections. Teams using `split`
mode MUST ensure experiments do not corrupt shared state (via feature flags,
staging databases, or other isolation mechanisms).

#### Scenario: Experiment pod makes database call
- **WHEN** an experiment pod queries a database
- **THEN** the call succeeds and reaches the database regardless of traffic mode
