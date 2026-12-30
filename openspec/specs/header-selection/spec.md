# header-selection Specification

## Purpose

Lets a tester or a client choose one experiment, or production, by name in a
request header, for the experiments that allow it.

## Requirements

### Requirement: A request can choose an experiment by name

For a `split` Experiment with `selectByHeader: true`, the controller SHALL route
a request to its host with the header `x-expo-experiment` to the experiment when
the value is the experiment's full name or its name without the
`experiment-dyn-` prefix.

#### Scenario: Short name
- **WHEN** Experiment `experiment-dyn-checkout-v2` sets `selectByHeader: true` and
  a request to its host has `x-expo-experiment: checkout-v2`
- **THEN** the experiment serves it

#### Scenario: Full name
- **WHEN** the header is `x-expo-experiment: experiment-dyn-checkout-v2`
- **THEN** the experiment serves it

#### Scenario: Experiment with no percentage
- **WHEN** that Experiment has `trafficPercent: 0`
- **THEN** requests that name it reach it, and others do not

### Requirement: Selection by header is opt-in per experiment

`selectByHeader` SHALL default to `false`. The controller SHALL NOT route by name
to an Experiment that does not set it to `true`, whatever other Experiments on the
host set.

#### Scenario: Experiment that did not opt in
- **WHEN** a request names an Experiment that does not set `selectByHeader`
- **THEN** the request is routed as if it had no `x-expo-experiment` header

### Requirement: A request can choose production

While at least one Experiment on a host sets `selectByHeader: true`, a request to
the host with `x-expo-experiment: production` SHALL be served by production,
whatever its bucket or cookies. An Experiment whose name without the prefix is
`production` SHALL NOT be allowed to set `selectByHeader: true`.

#### Scenario: User of an experiment asks for production
- **WHEN** a request has the bucket of a sticky Experiment and
  `x-expo-experiment: production`
- **THEN** production serves it

#### Scenario: Weighted host
- **WHEN** the host's Experiments are not sticky and many requests carry
  `x-expo-experiment: production`
- **THEN** production serves all of them

#### Scenario: Reserved name
- **WHEN** a user applies Experiment `experiment-dyn-production` with
  `selectByHeader: true`
- **THEN** admission rejects it

### Requirement: The name comes before every other rule

The controller SHALL apply the name header first, then the `match` rules, then the
bucket or the weights.

#### Scenario: Name against another experiment's bucket
- **WHEN** two Experiments share a host, and a request has a bucket of the first
  and names the second, which allows it
- **THEN** the second serves it

#### Scenario: Name against another experiment's match rule
- **WHEN** a request satisfies the `match` rule of the first and names the second
- **THEN** the second serves it

### Requirement: An unknown name changes nothing

A request that names an experiment that does not exist, is not running, or is on
another host SHALL be routed as if it had no `x-expo-experiment` header.

#### Scenario: Stopped experiment
- **WHEN** a request names an Experiment that was disabled
- **THEN** the request follows its bucket, or goes to production without one

### Requirement: A response to a selected request says who served it

The response to a request that was routed by name SHALL carry the header
`x-expo-served-by` with the full name of the experiment, or `production`. Other
responses SHALL NOT carry it, so its absence tells a tester that the name was not
used.

#### Scenario: Name was used
- **WHEN** a request is routed to `experiment-dyn-checkout-v2` by name
- **THEN** its response has `x-expo-served-by: experiment-dyn-checkout-v2`

#### Scenario: Name was unknown
- **WHEN** a request names an experiment that does not exist
- **THEN** its response has no `x-expo-served-by` header

### Requirement: Selection by header is outside the traffic budget

Requests chosen by name SHALL NOT count against the host's traffic budget, as
requests that satisfy `match` do not, and SHALL NOT change the user's bucket.

#### Scenario: Header is removed again
- **WHEN** a user sends some requests with the header and then one without it
- **THEN** the last one follows the user's bucket, as before
