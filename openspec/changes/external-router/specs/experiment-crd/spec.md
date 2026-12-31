# Spec Delta

## ADDED Requirements

### Requirement: Experiment spec has a router field

The Experiment spec SHALL accept the optional field `router`, whose only value is
`external`. Unset SHALL mean the traffic backend of the cluster. Outside `split` mode
the field has no effect, and `expo lint` SHALL warn about it.

#### Scenario: Unknown value
- **WHEN** a user applies an Experiment with `router: custom`
- **THEN** the API server rejects it

#### Scenario: Field outside split mode
- **WHEN** `expo lint` reads an experiment with `traffic: none` and `router: external`
- **THEN** it prints a warning that names the field

### Requirement: Routing rules cannot be set with an external router

Admission and `expo lint` SHALL reject `match`, `splitBy: user`, `selectByHeader: true`
and `experimentGroup` on a `split` Experiment with `router: external`, on every
backend, with a message that names the field. The external router makes these choices.

#### Scenario: Match with an external router
- **WHEN** a user applies a `split` Experiment with `router: external` and `match`
- **THEN** admission rejects it, and names `spec.match` and the external router

#### Scenario: Match without an external router
- **WHEN** `expo lint` reads a `split` experiment with `match` and no `router`
- **THEN** it reports nothing about `match`
