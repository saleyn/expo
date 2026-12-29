# Spec Delta

## ADDED Requirements

### Requirement: Experiment spec has user pinning fields

An `Experiment` spec SHALL accept two optional fields: `splitBy` (enum: `request`
or `user`, default `request`), which says whether `trafficPercent` is a share of
requests or of users, and `selectByHeader` (boolean, default `false`), which lets
requests choose the experiment by name. They apply to `split` mode only; `expo
lint` SHALL warn when one differs from its default in another mode.

#### Scenario: Fields are omitted
- **WHEN** a user creates a `split` Experiment without the two fields
- **THEN** it is routed by weight, and requests cannot choose it by name

#### Scenario: Unknown value
- **WHEN** a user applies an Experiment with `splitBy: session`
- **THEN** the API server rejects it

#### Scenario: Field set outside split mode
- **WHEN** `expo lint` reads an experiment with `traffic: none` and
  `selectByHeader: true`
- **THEN** it prints a warning that names the field

### Requirement: User pinning fields need the gateway backend

Admission and `expo lint` SHALL reject `splitBy: user` and `selectByHeader: true`
when the active backend is `nginx`, and for an experiment in synced mode, with a
message that names the field.

#### Scenario: Active backend is nginx
- **WHEN** a user applies an Experiment with `selectByHeader: true` and the active
  backend is `nginx`
- **THEN** admission rejects it, and names `selectByHeader` and the backend

#### Scenario: Synced experiment
- **WHEN** `expo lint` reads an experiment with `mode: synced` and `splitBy: user`
- **THEN** it reports an error that names `splitBy`

### Requirement: Experiment status lists the buckets

The status of a sticky Experiment SHALL list the buckets that it owns, so that an
operator can tell which users get it.

#### Scenario: Buckets are visible
- **WHEN** a sticky Experiment with `trafficPercent: 10` is routed
- **THEN** its status lists 10 buckets, and no other Experiment on the host lists
  any of them
