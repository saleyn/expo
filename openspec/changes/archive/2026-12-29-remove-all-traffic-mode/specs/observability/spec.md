## MODIFIED Requirements

### Requirement: Traffic split gauge

The controller SHALL expose `expo_experiment_traffic_percent` as a gauge giving
the traffic share applied to a `split` experiment, from `0` to `100`. It SHALL
emit a series only for experiments in `split` mode.

#### Scenario: Split percentage is exposed
- **WHEN** a `split` Experiment serves `trafficPercent: 10`
- **THEN** `expo_experiment_traffic_percent` for that experiment is `10`

#### Scenario: Non-split experiments have no percentage series
- **WHEN** an Experiment is in `none` mode
- **THEN** no `expo_experiment_traffic_percent` series exists for it
