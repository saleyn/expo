# Proposal

## Why

A `split` picks a side for each request, so a user's retry can hit production and
then the experiment: one user, two code versions. Testers also have no common way
to ask for one experiment; each experiment must define its own `match` rule.

## What Changes

- **Sticky split.** A new field `splitBy` says what `trafficPercent` counts:
  `request`, the default, as today, or `user`. With `user`, the chosen users always
  get the experiment and the others always get production. Every user has a bucket
  from 00 to 99, and each sticky experiment owns some buckets. Requests without a
  bucket go to production.
- **Selection by header.** A new field `selectByHeader: true`, off by default and
  set per experiment, lets a request choose that experiment by name with the
  header `x-expo-experiment`. The value `production` forces production.
- **Edge buckets for Envoy Gateway.** An optional chart installs a filter that
  finds or assigns the bucket: from a cookie, from a hash of a user ID header, or
  at random for a browser's page load. Other gateways can set the bucket header
  `x-expo-bucket` themselves.
- **Route annotation** `expo.aleynikov.org/edge-buckets: "true"`, by which the
  platform owner declares on a production `HTTPRoute` that its edge sets
  `x-expo-bucket`. Without it, an experiment with `splitBy: user` is not routed.
- **Fewer route rules.** The rules that an experiment adds for several production
  rules, today for `match` and now also for names and buckets, are merged where
  their settings are equal, because a route holds at most 16.
- Both fields need the `gateway` backend and dynamic mode. Admission and
  `expo lint` reject them on `nginx`. Experiments that set neither field behave as
  before.

## Capabilities

### New Capabilities
- `sticky-split`: which users a sticky experiment gets, how it owns buckets, and
  how ownership changes with `trafficPercent`.
- `header-selection`: choosing an experiment, or production, by name in a request
  header.
- `edge-buckets`: how the edge finds, assigns and protects a user's bucket.

### Modified Capabilities
- `traffic-backend`: the gateway backend routes a sticky experiment by bucket
  rules, does not weight the production rules for it, and merges the rules it adds.
- `traffic-routing`: `trafficPercent` is a share of buckets for a sticky
  experiment, and sticky and non-sticky splits cannot divide one host.
- `experiment-crd`: the new fields, and the buckets in the status.

## Impact

- **API:** two optional spec fields, one status field and one route annotation; CRD
  and both charts.
- **Code:** the gateway router, host shares, admission webhook, `expo lint`,
  `expo create`.
- **New chart** `charts/expo-edge-buckets` for Envoy Gateway.
- **Tests:** gateway end-to-end suite with Envoy Gateway.
- **Security:** `selectByHeader` lets anyone who can send the header reach the
  experiment, outside the traffic budget. It is opt-in for that reason.
- **Order:** builds on `remove-all-traffic-mode`, which should be archived first.
