# Proposal

## Why

Some hosts are routed by a proxy that Expo cannot configure, for example an
nginx that parses POST bodies and routes by a hash of some fields. Today such a
proxy can use only `traffic: none`, where the user creates the Service by hand
and loses the live percentage, the traffic budget and a safe order of cleanup.

## What Changes

- **New field `router`.** `router: external` on a `split` experiment says that
  something outside Expo sends the traffic. Unset, the default, keeps the
  traffic backend of the cluster. It is set per experiment, since such a proxy
  usually serves only some hosts.
- **Expo publishes the share.** The experiment Service carries the host and the
  share of traffic to send. The external router reads them, chooses the side of
  each request, and falls back to production.
- **Expo leaves the routing alone.** No canary Ingress and no change to an
  `HTTPRoute` for such an experiment.
- **The rest stays.** `trafficPercent`, `expo set-traffic`, TTL, disable on
  merge and the budget of the host work as for any other split. The budget
  limits the published share, because Expo cannot measure the real one.
- **Status says so.** `TrafficRouted` is `True` with the reason `Delegated`, and
  `status.traffic.backend` is `external`.
- **Cleanup waits.** Before Expo removes the pods, it publishes a share of 0 and
  waits for the time in the new manager flag `--external-router-drain`, 30
  seconds by default, so that a router has time to notice.
- **Not combined.** `match`, `splitBy: user`, `selectByHeader` and
  `experimentGroup` are rejected with `router: external`, as is synced mode. An
  external and a cluster-routed experiment cannot divide one host.

Experiments that do not set `router` behave as before.

## Capabilities

### New Capabilities
- `external-router`: what Expo publishes for a router it does not control, what
  that router must do, and how Expo reports, limits and ends such an experiment.

### Modified Capabilities
- `traffic-backend`: an experiment may opt out of the backend that the operator
  selects, and the status can name `external`.
- `experiment-crd`: the new field.
- `synced-mode`: the field is refused.

## Impact

- **API:** one optional spec field, one label and three annotations on the
  experiment Service, one manager flag; CRD and both charts. The label and
  annotations are a public contract once released.
- **Code:** traffic router selection, the cleanup and deletion paths, host
  sharing, admission webhook, `expo lint`, `expo create`.
- **Docs:** a how-to with a working example router that hashes a body field.
- **Tests:** envtest, chart tests, and a k3d end-to-end spec with that example.
- **Limits:** Expo cannot tell whether the router obeys. One that ignores the
  share can send more than the budget.
- **Release:** after 0.3.0.
