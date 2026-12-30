# Tasks

## 1. Prove the edge filter

- [x] 1.1 On a throwaway k3d cluster with the pinned Envoy Gateway version, run a
  minimal Lua filter that hashes a user ID header into `x-expo-bucket`, and verify
  that the route is picked with the new header, that the response can set a cookie,
  and that 1,000 IDs split close to 10% and stay stable. Record the result in
  design.md. If it fails, stop and revise the plan with the user

## 2. Selection by header

- [x] 2.1 Add `selectByHeader` to the Experiment spec, run `make manifests
  generate`, update the CRD copy in `dist/chart`, and verify the `api/v1` tests
  cover the default
- [x] 2.2 Reject the field on the `nginx` backend, in synced mode and for the
  reserved name in admission and `expo lint`, warn outside `split`, and verify with
  webhook and CLI tests
- [x] 2.3 Merge the `match` rules that an experiment adds for production rules with
  equal settings, and verify with route tests both scenarios of "Rules added for
  one experiment are merged", restore on cleanup, and the cleanup of rules that an
  earlier release wrote
- [x] 2.4 Write the name rules and the `production` rules in the gateway router, in
  the order that design.md gives, with `x-expo-served-by`, and verify every
  scenario of `header-selection` with route tests, including restore on cleanup and
  a production rule that has a response header filter
- [x] 2.5 Report the rule limit without changing the route, and verify with a test
  that brings a route over 16 rules
- [x] 2.6 Add the field to the experiments chart and `expo create`, and verify
  `make chart-check chart-golden` and the CLI tests pass
- [x] 2.7 Document the field, the header, the exposure and how to remove the header
  at a public edge, with an example file, and verify `expo lint` accepts the
  example and all doc links resolve
- [x] 2.8 Add a gateway end-to-end spec with two experiments on one host, and
  verify names, `production` and an unknown name with `make test-k3d-gateway`

## 3. Sticky split

- [x] 3.1 Add `splitBy` to the spec and the owned buckets to the status, regenerate,
  update the CRD copy in `dist/chart`, reject `splitBy: user` on `nginx` and in
  synced mode, and verify with the `api/v1`, webhook and CLI tests
- [x] 3.2 Require the annotation `expo.aleynikov.org/edge-buckets` on the production
  route, and verify its three scenarios with envtest, including that adding it
  starts the routing
- [x] 3.3 Implement bucket ownership (first bucket, rise, fall, separate per host,
  release), and verify each `sticky-split` ownership scenario with unit tests
- [x] 3.4 Write the bucket rules without weighting production, and verify with
  route tests, including restore, `experimentGroup`, and a change of `splitBy` on a
  running experiment
- [x] 3.5 Refuse a mix of `splitBy` values on one host, and verify both
  scenarios with envtest
- [x] 3.6 Verify with envtest that an experiment keeps its buckets when its pods
  become unready and when the controller restarts
- [x] 3.7 Add the field to the experiments chart and `expo create`, and verify the
  chart checks and CLI tests pass
- [x] 3.8 Document `splitBy`, the bucket header and annotation for other gateways,
  and the limits, including an API with few large clients. Add tables that compare
  the modes by example user, by single request and by goal. Update the stickiness limitation in `docs/architecture.md` and
  `docs/api.md`, and verify the example with `expo lint` and the doc links

## 4. Edge buckets for Envoy Gateway

- [x] 4.1 Create `charts/expo-edge-buckets` with the filter and its values, and
  verify it with `helm lint --strict` and a render in CI
- [x] 4.2 Verify the hash in a unit test: same bucket for IDs that differ in case
  or surrounding spaces, and the even spread that the spec gives
- [x] 4.3 Document the installation, the ID header's requirements and the cookie,
  and verify the documented commands on the test cluster

## 5. Integration

- [x] 5.1 Add an end-to-end spec with the filter and a sticky experiment that
  covers the `edge-buckets` scenarios, a percentage that rises and falls, and a
  forged header, and verify with `make test-k3d-gateway`
- [x] 5.2 Run `make test`, `make lint` and `make test-k3d`, and verify that all pass
  and the changed lines meet the coverage target

## Workflow follow-up

- Archive `remove-all-traffic-mode` before this change.
