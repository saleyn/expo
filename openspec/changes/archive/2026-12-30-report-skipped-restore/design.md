# Design

## Context

`stripSplit` removes an experiment from a route and applies the splits of the others
again. It ignored an error of the second step on purpose: the route belongs to the
platform, and the others report the error in their own passes. The experiment that
ends has no later pass that could tell: the next one finds a route without it.

## Goals / Non-Goals

**Goals:** a restore that is not complete is visible on the experiment that ended.

**Non-Goals:** other weights after a restore than today; a report for a deleted rule
or for hand-edited weights, which the recorded ones replace.

## Decisions

**A condition of its own, not `TrafficRouted`.** A stopped experiment keeps the
conditions of its last run, and `Ready` depends on `TrafficRouted`. The new one is
absent in the normal case and does not affect `Ready`.

**Cleanup still succeeds.** An error would retry a restore that can never be
complete, and would hold the finalizer of a deleted experiment.

**A running pass reports only lost weights.** It takes the route apart and puts it
together again. A rewritten rule then becomes the new original, so nothing is lost.
Next to an added backend the original weights are unknown from then on, and only
this pass knows it.

**The condition survives a status conflict.** The next pass computes every other
field again, but not this one, so it is written to the latest version at once. The
Event is sent by the pass that restores, for the same reason.

**It goes when the experiment starts again.** A later clean restore does not remove
it, since the rule it names can still need attention.

## Risks / Trade-offs

- An experiment that is deleted has no status. The Event and the log remain, and only
  the log if the object is already gone.
