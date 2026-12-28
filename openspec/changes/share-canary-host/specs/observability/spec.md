## MODIFIED Requirements

### Requirement: Experiment condition gauge

The controller SHALL expose `expo_experiment_condition` as a gauge valued `1`,
with one series per Experiment and status condition type, carrying the condition
`type` and its `status` (`true`, `false`, or `unknown`) as labels. This surfaces
failures such as a refused traffic share without putting messages in labels.

#### Scenario: Traffic conflict is observable as a condition
- **WHEN** an Experiment is refused because its host would exceed the traffic
  budget, setting `TrafficRouted=False`
- **THEN** `expo_experiment_condition{type="TrafficRouted",status="false"}` for
  that experiment is valued `1`
