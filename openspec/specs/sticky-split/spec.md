# sticky-split Specification

## Purpose

Keeps each user on one side of a split, so that retries and later requests of a
user reach the same version, while the share of users stays adjustable.

## Requirements

### Requirement: A sticky experiment receives users by bucket

A `split` Experiment with `splitBy: user` is sticky. The controller SHALL route a
request to it when the request's bucket, the header `x-expo-bucket` with a value
from `00` to `99`, is one that the experiment owns. It SHALL own as many buckets as
its `trafficPercent`, and all requests of those buckets SHALL reach it.

#### Scenario: Requests of one user stay on one side
- **WHEN** a sticky Experiment owns bucket `37` and many requests arrive with
  `x-expo-bucket: 37`
- **THEN** all of them reach the experiment

#### Scenario: Share of users
- **WHEN** a sticky Experiment has `trafficPercent: 10` and requests arrive evenly
  over all 100 buckets
- **THEN** exactly the requests of 10 buckets reach the experiment

### Requirement: Requests without a bucket go to production

The controller SHALL leave a request without a valid `x-expo-bucket` on production
when the host's split Experiments are sticky, so that a missing or broken edge
filter exposes nobody.

#### Scenario: No bucket header
- **WHEN** a request without `x-expo-bucket` reaches a host with a sticky
  Experiment, and no name header or `match` rule selects it
- **THEN** production serves it

#### Scenario: Invalid bucket
- **WHEN** a request has `x-expo-bucket: abc`
- **THEN** production serves it

### Requirement: Changing the percentage moves only the difference

When `trafficPercent` of a sticky Experiment rises, the controller SHALL keep the
buckets it owns and add free ones. When it falls, the controller SHALL release the
buckets that were added last and keep the rest.

#### Scenario: Percentage rises
- **WHEN** `trafficPercent` changes from 5 to 20
- **THEN** the first 5 buckets still reach the experiment, and 15 more do

#### Scenario: Percentage falls
- **WHEN** `trafficPercent` then changes from 20 to 5
- **THEN** the same 5 buckets as at first reach the experiment
- **AND** the other 15 return to production

### Requirement: Sticky experiments on one host own separate buckets

A bucket of a host SHALL belong to at most one sticky Experiment. When an
Experiment joins, changes or leaves the host, the buckets of the others SHALL NOT
change.

#### Scenario: One of two experiments leaves
- **WHEN** two sticky Experiments share a host and the first is disabled
- **THEN** the second owns the same buckets as before
- **AND** the buckets of the first go to production

### Requirement: Bucket ownership survives interruptions

An enabled sticky Experiment SHALL keep its buckets when its pods stop being
ready, when the controller restarts, and when routing is withdrawn and applied
again. It SHALL release them when it is disabled or deleted, or when
`splitBy` changes to `request`.

#### Scenario: Pods become unready and recover
- **WHEN** no pod of a sticky Experiment is ready, and later one is
- **THEN** its users get production meanwhile, and the same users return to the
  experiment afterwards

### Requirement: Experiments start at different buckets

The controller SHALL derive the first bucket of a new sticky Experiment from its
name, so that successive experiments do not all select the same users.

#### Scenario: Two experiments, one after the other
- **WHEN** two sticky Experiments whose names give different first buckets run on
  a host at different times
- **THEN** each starts at its own first bucket

### Requirement: Splits by user and by request do not divide one host

The controller SHALL refuse to route a `split` Experiment with a `trafficPercent`
above 0 on a host where another active one with a percentage has a different
`splitBy`, because a split by request would also send the users that are pinned to
production to its experiment at random. The refused Experiment SHALL report
`TrafficRouted=False` and name the other.

#### Scenario: Split by request joins a sticky host
- **WHEN** an Experiment with `splitBy: request` and `trafficPercent: 5` starts on
  a host that has an active sticky Experiment
- **THEN** it is not routed, and its `TrafficRouted` condition names the sticky one

#### Scenario: Experiment without a percentage joins a sticky host
- **WHEN** an Experiment with `trafficPercent: 0` and a `match` rule starts on that
  host
- **THEN** it is routed

### Requirement: Sticky split needs an edge that sets buckets

The controller SHALL route a sticky Experiment only when the production route of
its host has the annotation `expo.aleynikov.org/edge-buckets: "true"`, which
declares that the edge sets `x-expo-bucket` and drops the value a client sends.
Without it, the Experiment SHALL report `TrafficRouted=False` with a message that
names the route and the annotation.

#### Scenario: Route is not annotated
- **WHEN** a sticky Experiment's production route lacks the annotation
- **THEN** the route is not changed, and the condition names the route and the
  annotation

#### Scenario: Annotation is added
- **WHEN** the platform owner then adds the annotation to the route
- **THEN** the Experiment is routed without a change to the Experiment

#### Scenario: Annotation is removed from a running experiment
- **WHEN** the annotation is removed while a sticky Experiment is routed
- **THEN** its bucket rules are removed, and its users get production
