# Spec Delta

## ADDED Requirements

### Requirement: Synced mode refuses an external router

Rendering and `expo lint` SHALL fail for an experiment with `mode: synced` and
`router: external`, with a message that names the field. Without the controller nothing
could withdraw the share when pods are not ready, or wait before they are removed.

#### Scenario: Synced experiment with an external router
- **WHEN** the chart renders an experiment with `mode: synced` and `router: external`
- **THEN** rendering fails with an error that says `router: external` needs mode
  `dynamic`
