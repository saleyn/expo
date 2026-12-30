## MODIFIED Requirements

### Requirement: Gateway backend restores the production route

When a `split` Experiment under the `gateway` backend is disabled, expires, is
deleted, or leaves `split` mode, the controller SHALL remove the experiment's
backends and rules from the production route and restore the weights it changed,
leaving the route as it was before the experiment. Rules that another writer
added, removed or reordered in the meantime SHALL NOT change which weights a rule
gets back. A rule whose backends another writer replaced in the meantime, without
those of experiments, SHALL be left as that writer left it. A rule in which only
weights were changed SHALL get the recorded weights back. A restore SHALL NOT leave
every production backend of a rule at weight 0: when nothing tells the original
weights, each backend SHALL get an equal share.

#### Scenario: Route is restored on disable
- **WHEN** a `split` Experiment that weighted a production route is disabled
- **THEN** the route has no backend or rule that refers to the experiment
  Service
- **AND** each rule's production weights equal their values before the
  experiment

#### Scenario: A rule was inserted while the experiment ran
- **WHEN** another writer inserts a rule at the front of the weighted route and
  the Experiment is then disabled
- **THEN** each production rule has the weights it had before the experiment

#### Scenario: Restoration is idempotent
- **WHEN** cleanup runs again after the route was already restored, or after the
  route was deleted
- **THEN** it succeeds without changing anything

#### Scenario: Backends were replaced by hand
- **WHEN** another writer replaces the backends of a weighted rule and the
  Experiment is then disabled
- **THEN** the rule has the backends and weights of that writer

#### Scenario: Weights alone were edited by hand
- **WHEN** another writer changes only the weights of a weighted rule and the
  Experiment is then disabled
- **THEN** the rule has the weights it had before the experiment

#### Scenario: The record is deleted at 100 percent
- **WHEN** an Experiment has 100 percent of a route, someone deletes the split
  annotation, and the Experiment is then disabled
- **THEN** the production backends of each rule have equal weights above 0

## ADDED Requirements

### Requirement: Gateway backend reports a skipped restore

When another writer's change keeps the controller from putting back the recorded
weights of a rule, or from keeping the splits of other experiments on the route, it
MUST set the condition `RestoreSkipped` of the experiment to True with reason
`RouteChanged`. The message MUST name the route and what was left. The controller
MUST also emit a warning Event, and the cleanup SHALL still succeed.

#### Scenario: The other split does not fit the changed route
- **WHEN** two experiments split a route, another writer gives a rule backend
  weights above the limit, and one of the experiments is disabled
- **THEN** that experiment is `Disabled` with `RestoreSkipped=True`, and the message
  names the route and the other experiment
- **AND** the route keeps the weights of the other writer

#### Scenario: Backend added while the experiment runs
- **WHEN** another writer adds a backend to a weighted rule of a running experiment
- **THEN** the experiment has `RestoreSkipped=True`, and the message says that the
  rule did not get its original weights back

### Requirement: The RestoreSkipped condition lasts until the experiment restarts

The condition SHALL be absent when nothing was skipped, SHALL NOT affect `Ready`, and
SHALL stay until the experiment is started again.

#### Scenario: Experiment is started again
- **WHEN** a disabled experiment with `RestoreSkipped=True` is enabled
- **THEN** it has no `RestoreSkipped` condition

#### Scenario: Complete restore
- **WHEN** an experiment is disabled and the route gets back what it had
- **THEN** the experiment has no `RestoreSkipped` condition

#### Scenario: Status write conflicts
- **WHEN** the status write of the pass that skipped a restore meets a conflict
- **THEN** the condition is on the stored experiment all the same
