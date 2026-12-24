# Spec Delta

## Purpose

Lets a `split` experiment decide membership once at the edge and carry it through
the call graph in a propagation carrier (OpenTelemetry baggage or a
mesh-propagated header), so every service that has an experiment
variant serves exactly the requests whose parent was selected, and the traffic
split is applied only once.

## ADDED Requirements

### Requirement: Membership is decided once at the edge

When an experiment participates in tag propagation, the controller SHALL
configure the edge route to decide membership exactly once — by the `split`
weight, the `match` rules, or both — and stamp a tag identifying the experiment
group. Downstream hops SHALL route on that tag and SHALL NOT re-evaluate the
weight.

#### Scenario: Weight is applied only at the edge
- **WHEN** a request enters through the edge for an experiment group at
  `trafficPercent: 10`
- **THEN** the edge selects it into the group with ~10% probability and tags it
- **AND** no downstream service applies the 10% weight again

#### Scenario: Tagged request stays in the experiment across hops
- **WHEN** a request tagged into the group reaches a downstream service that has
  a variant for that group
- **THEN** that service routes the request to its experiment variant, not
  production

### Requirement: The edge owns the tag as a trust boundary

The controller SHALL configure the edge route to strip any inbound experiment
tag (baggage entry or promoted header) from external clients before deciding
membership, and to set the tag authoritatively. A client SHALL NOT be able to
place itself into a weighted experiment by sending the tag.

#### Scenario: Inbound client tag is stripped
- **WHEN** an external client sends the experiment tag on an inbound request
- **THEN** the edge removes it before deciding membership
- **AND** the client's membership is determined only by the weight and `match`
  rules

#### Scenario: Opt-in pinning still works through match
- **WHEN** a request carries a configured `match` header or cookie
- **THEN** the edge tags it into the experiment regardless of the weight, as
  `match` already allows

### Requirement: Membership is carried by a pluggable propagation carrier

The membership tag SHALL be propagated across hops by an operator-chosen carrier:
a W3C `baggage` entry that OpenTelemetry context propagation forwards, or a
header that a service mesh forwards. The chosen carrier SHALL be a request-path
propagation mechanism only and SHALL NOT require an OpenTelemetry metrics or
tracing pipeline. For routing, the data plane SHALL match a dedicated routing
header promoted from the carrier, not the raw composite `baggage` header.

#### Scenario: Baggage carrier propagates membership downstream
- **WHEN** the baggage carrier is in use and a tagged request calls a downstream
  service through an OTel-instrumented client
- **THEN** the downstream service receives the experiment tag in `baggage`

#### Scenario: Mesh-header carrier needs no OpenTelemetry
- **WHEN** the mesh-header carrier is in use
- **THEN** the mesh forwards the tag header across hops with no OpenTelemetry
  dependency on the services

#### Scenario: Routing matches the promoted header
- **WHEN** a service's variant route evaluates a request
- **THEN** it matches on the promoted routing header, and a request whose carrier
  was never promoted to that header is not matched by the tag

### Requirement: Experiments share membership through a group

The Experiment SHALL accept an optional `experimentGroup` identifier. Experiments
with the same `experimentGroup` SHALL route on the same tag, so a multi-service
experiment shares one membership decision. An Experiment without an
`experimentGroup` SHALL behave as today, with edge-only weighting and no tag.

#### Scenario: Two services share one experiment group
- **WHEN** experiments for service A and service B both set
  `experimentGroup: checkout-v2`
- **THEN** both route on the same tag, and a request selected into the group at
  the edge reaches the experiment variant of whichever of A and B it calls

#### Scenario: No group preserves edge-only behavior
- **WHEN** an experiment sets no `experimentGroup`
- **THEN** it is routed exactly as a `split` experiment is today, with no tag set

### Requirement: Absent tag falls back to production

At any hop, if the membership tag is absent — because a service does not
propagate the carrier, or an asynchronous boundary dropped it — that hop SHALL
serve production. A dropped tag SHALL degrade to a less complete experiment,
never to serving a wrong variant.

#### Scenario: Non-propagating hop serves production
- **WHEN** a tagged request passes through a service that does not propagate the
  carrier, and a further downstream service has a variant
- **THEN** the further service receives no tag and serves production

#### Scenario: Async boundary drops the tag safely
- **WHEN** a tagged request is enqueued and later processed by a worker that did
  not carry the tag
- **THEN** the worker's downstream calls serve production, and no variant
  receives untagged traffic as if it were tagged

### Requirement: Expo generates routing, not propagation

The controller SHALL generate the per-service variant routing (the promoted-header
match sending tagged requests to the experiment's own Service) and the edge
strip/set of the tag. It SHALL NOT be responsible for making application code or
the mesh propagate the carrier; carrier propagation is a documented prerequisite.

#### Scenario: Variant route is generated for the experiment's service
- **WHEN** an experiment in a group is reconciled under the `gateway` backend
- **THEN** a header-match rule routing the group's tag to that experiment's
  Service is added to the route serving its host

#### Scenario: Missing propagation is a documented prerequisite, not a controller error
- **WHEN** services in the group do not propagate the carrier
- **THEN** the controller still reconciles successfully and routing falls back to
  production per the fallback requirement, rather than reporting a controller
  error
