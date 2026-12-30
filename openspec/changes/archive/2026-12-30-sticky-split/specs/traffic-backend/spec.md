# Spec Delta

## MODIFIED Requirements

### Requirement: `gateway` backend realizes split on the production HTTPRoute

When the active backend is `gateway`, the controller SHALL realize `split` mode
by adding the experiment Service as a weighted backend to every rule of the
existing `HTTPRoute` for the experiment's `host`, at `trafficPercent` percent of
each rule, and SHALL NOT create a separate route. When several split Experiments
share a host, each SHALL add its own weighted backend to those rules, and the
production backends SHALL keep the remainder. `match` SHALL add rules to that
route sending matching requests to the experiment Service. For an Experiment with
`splitBy: user`, the controller SHALL add rules for the buckets it owns instead of
a weighted backend, and SHALL leave the weights of the production rules as they
are.

#### Scenario: Production route is weighted on the gateway backend
- **WHEN** a `split` Experiment with `host: api.example.com` and
  `trafficPercent: 10` is reconciled under the `gateway` backend, and one
  `HTTPRoute` in its namespace lists `api.example.com` in `spec.hostnames`
- **THEN** each rule of that route weights the experiment Service to 10% and its
  production backends to 90% in total
- **AND** no other `HTTPRoute` and no canary Ingress is created

#### Scenario: Shared host adds a weighted backend per experiment
- **WHEN** two `split` Experiments with `host: api.example.com`, `trafficPercent`
  5 and 10, are reconciled under the `gateway` backend
- **THEN** each rule of the route weights each experiment Service to its own
  percentage
- **AND** the production backends keep 85% in total

#### Scenario: trafficPercent change re-weights the route
- **WHEN** the Experiment's `trafficPercent` changes from 10 to 15
- **THEN** the route's rules weight the experiment Service to 15%

#### Scenario: Header match sends matching requests to the experiment
- **WHEN** the Experiment sets `match.header` `{name: X-Canary, value: "true"}`
- **THEN** requests to the host with `X-Canary: true` reach the experiment
  Service on every path the route serves
- **AND** other requests follow the weights

#### Scenario: Sticky experiment leaves the weights alone
- **WHEN** a sticky Experiment with `trafficPercent: 10` is reconciled under the
  `gateway` backend
- **THEN** the route has rules that send its buckets to the experiment Service
- **AND** the production rules keep their backends and weights

## ADDED Requirements

### Requirement: Rules added for one experiment are merged

When the gateway backend adds rules to a route that select requests by a name,
`match` or bucket, it SHALL use one rule for all production rules whose filters,
timeouts and other settings are equal, as far as the Gateway API limit on matches
per rule allows. The merge SHALL NOT change which side serves a request.

#### Scenario: Route with several production rules
- **WHEN** a route has five production rules with equal settings and different
  paths and backends, and three Experiments each use `splitBy: user` and
  `selectByHeader: true`
- **THEN** all three are routed, and the route has at most 16 rules

#### Scenario: Production rules with different filters
- **WHEN** one of the production rules rewrites the path and the others do not
- **THEN** requests to the experiment on that rule's path are rewritten, and
  requests on the other paths are not

### Requirement: Gateway route limits are reported

When the rules for names, `match` and buckets would exceed what Gateway API allows
in one `HTTPRoute`, the controller SHALL NOT change the route, and SHALL report
`TrafficRouted=False` with the number of rules needed and the number allowed.

#### Scenario: Too many rules
- **WHEN** an Experiment would bring a route to more than 16 rules
- **THEN** it reports the limit in its `TrafficRouted` condition
- **AND** the experiments that are routed already keep their routing
