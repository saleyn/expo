# Proposal

## Why

When another writer changes a production `HTTPRoute` while an experiment is on it,
the controller cannot always put the route back as it was. It leaves the other
writer's rule alone, or takes the splits of other experiments off the route, and
says nothing. The ended experiment looks as if its cleanup was complete.

`docs/architecture.md` also described an older restore, by rule count.

## What Changes

- An experiment gets the condition `RestoreSkipped`, with reason `RouteChanged`,
  when a restore was not complete. The message names the route, the rule and what
  was left, and the experiments whose splits came off with it. A warning Event and
  the log say the same.
- The spec says which hand edits win over the recorded weights and which do not.
  The weights themselves do not change.
- The documentation describes the restore in one place.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `traffic-backend`: precise restore rules, and the report of a skipped restore.

## Impact

- `api/v1`: a condition type. No change of the CRD schema.
- `internal/controller`: gateway router, status.
- `docs/`.
