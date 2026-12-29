# Design

## Context

Experiment pods reach production users in two ways. `split` gives a weighted
share at the edge, on the Ingress or HTTPRoute, and `all` puts the experiment
pods into the production Service's endpoint pool. Only `all` does this. The
controller adds the baseline labels to experiment pods in `all` mode alone
(`podTemplateLabels` in `internal/controller/baseline.go`), so the Service's
selector finds them. Pool membership is therefore decided by one code path,
which this change removes. See proposal.md for the motivation.

## Goals / Non-Goals

**Goals:**
- No mode sends user traffic to experiment pods by replica count.
- The API, webhook, controller, CLI, chart, dashboard and docs agree on two
  values, `none` and `split`.
- `baselineSelector` keeps its role of copying the pod template, and its
  validation keeps working.

**Non-Goals:**
- Sticky sides for `split` and `all`. This is a separate change.
- Migrating stored `all` experiments. The project has no active users.
- Changing the host budget or the `match` pinning.

## Decisions

**Remove `all` outright, with no deprecation period.** The project has no active
users, so there is no compatibility cost. A deprecation period would keep the
budget gap open for a release.

**Delete the pool-membership path instead of keeping it behind a flag.** Once
`all` is gone, no code path puts an experiment pod into a production Service
pool, so `podTemplateLabels` and the baseline-label copy go with it. The
alternative, keeping the labels for `split`, would put split pods in the pool
and change the meaning of `split`.

**Use REMOVED plus ADDED where scenario names change.** The sync tool matches
MODIFIED scenarios by name, so a MODIFIED block cannot drop a scenario that
mentions `all`. The two requirements that had such scenarios are therefore
removed and re-added under names that describe the split-only behavior:
"Controller withdraws an invalid split experiment from traffic" and "Synced mode
respects none and split traffic". Other requirements use MODIFIED.

**Keep the 30-second recheck for baseline-selector failures.** The requirement
that rechecked `all` experiments every 30 seconds is removed, but the withdraw
requirement still says that a split experiment whose baseline selector fails is
checked again at that interval. This keeps the change to the `all` behavior.

## Risks / Trade-offs

- **Stored `all` objects after upgrade.** Once the enum drops `all`, a stored
  Experiment with `traffic: all` fails validation, and the controller cannot
  update it. → Mitigation: delete such Experiments before upgrading. The project
  has no active users, so this is accepted.
- **Traffic-routing Purpose text.** The sync step keeps an existing Purpose
  section unchanged, so the Purpose line that mentions `all` stays until it is
  edited by hand after archive. → Mitigation: a task edits the Purpose line in
  the main spec after archive.

## Migration Plan

1. Land the API, webhook and controller changes with regenerated manifests.
2. Land the chart, CLI, dashboard and docs changes in the same PR, so the
   released artifacts agree.
3. Before upgrading a cluster that has `all` Experiments, delete them.
4. Roll back by reverting the PR. A stored `all` object is not restored by a
   revert.

## Resolved Questions

- The `experiment-crd` rule that rejected `split` without `baselineSelector` is
  removed from the spec. A split experiment may omit `baselineSelector`, as the
  `experiment-controller-core` spec already says. The rule was never enforced.
