## MODIFIED Requirements

### Requirement: `nginx` backend realizes split via canary Ingress

When the active backend is `nginx`, the controller SHALL realize `split` mode by
creating the experiment Service and a canary Ingress carrying the ingress-nginx
canary annotations, as the controller does today. When several split Experiments
share a host, the canary Ingress SHALL target one per-host splitter Service that
divides the host's canary traffic among those experiments by their
`trafficPercent` weights, because ingress-nginx sends canary traffic only to its
first alternative backend. `match` SHALL set the canary header/cookie annotations.

#### Scenario: Canary Ingress is created on the nginx backend
- **WHEN** a `split` Experiment with `host: api.example.com` is reconciled under
  the `nginx` backend
- **THEN** a canary Ingress for that host is created with the weight and match
  annotations
- **AND** no Gateway API object is created

#### Scenario: Shared host routes through one splitter
- **WHEN** two `split` Experiments with `host: api.example.com`, `trafficPercent`
  5 and 10, are reconciled under the `nginx` backend
- **THEN** one canary Ingress for that host targets the per-host splitter Service
- **AND** the splitter sends about 5% of requests to the first experiment and
  about 10% to the second

### Requirement: `gateway` backend realizes split on the production HTTPRoute

When the active backend is `gateway`, the controller SHALL realize `split` mode
by adding the experiment Service as a weighted backend to every rule of the
existing `HTTPRoute` for the experiment's `host`, at `trafficPercent` percent of
each rule, and SHALL NOT create a separate route. When several split Experiments
share a host, each SHALL add its own weighted backend to those rules, and the
production backends SHALL keep the remainder. `match` SHALL add rules to that
route sending matching requests to the experiment Service.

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
- **WHEN** the Experiment's `trafficPercent` changes from 10 to 25
- **THEN** the route's rules weight the experiment Service to 25%

#### Scenario: Header match sends matching requests to the experiment
- **WHEN** the Experiment sets `match.header` `{name: X-Canary, value: "true"}`
- **THEN** requests to the host with `X-Canary: true` reach the experiment
  Service on every path the route serves
- **AND** other requests follow the weights
