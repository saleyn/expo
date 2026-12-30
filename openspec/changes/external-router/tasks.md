# Tasks

## 1. Prove the contract

- [x] 1.1 On a throwaway k3d cluster, run an OpenResty proxy that reads a field
  of a JSON POST body, hashes it, and divides requests between two Services by
  annotations that are set by hand. Verify that 1,000 values split close to 10%
  and stay on one side, and measure how long it takes to follow a change. Record
  the result in design.md. If it fails, or needs more than read access to
  Services and EndpointSlices, stop and revise the plan with the user
- [x] 1.2 On the same cluster, delete an owner that has a finalizer in the
  foreground and in the background, verify in which case the owned pods outlive
  the finalizer, and correct the risk in design.md if it is different

## 2. The field

- [x] 2.1 Add `router` to the Experiment spec, run `make manifests generate`,
  update the CRD copy in `dist/chart`, and verify with envtest that `external`
  is accepted and another value is refused
- [x] 2.2 Reject `match`, `splitBy: user`, `selectByHeader` and
  `experimentGroup` with `router: external` in admission and `expo lint`, warn
  outside `split`, and verify with webhook and CLI tests, including that lint
  says nothing new about `match` alone
- [x] 2.3 Add the field to the experiments chart, `expo create` and `expo
  apply`, refuse it in synced mode, and verify that `make chart-check
  chart-golden` and the CLI tests pass
- [x] 2.4 Document the field in the API, experiment file, Helm values and CLI
  pages, and verify that the strict docs build passes

## 3. Publish the share

- [x] 3.1 Choose the traffic router per experiment and pass the Experiment at
  every call site, and verify that the existing tests pass unchanged
- [x] 3.2 Write the label, host and share with the Service in one apply, and
  verify the scenarios of "The experiment Service publishes the share" and "The
  published share is 0 unless the experiment may serve" with envtest
- [x] 3.3 Report `Delegated`, the backend `external` and the published share in
  the status, and verify with tests of the condition, the Event and the metrics
- [x] 3.4 Apply the budget, refuse a mixed host with `RouterConflict`, and leave
  external experiments out of the nginx splitter and the gateway weights. Verify
  both backends with tests, including the end of the conflict
- [x] 3.5 Move a running experiment between routers, and verify both directions
  on both backends, including the restored route
- [x] 3.6 Document the reasons `Delegated` and `RouterConflict` in the API and
  troubleshooting pages, and `external` in the metrics page, and verify the doc
  links

## 4. Drain

- [x] 4.1 Record `withdrawn-at` when the share falls to 0 and drop it when it
  rises, and verify with unit tests, including a share that never rose
- [x] 4.2 Let cleanup return the remaining time, and wait in disable, deletion,
  change of target clusters and change of workload type. Verify every scenario
  of "Pods stay until the router had time to leave" with tests that set the
  clock
- [x] 4.3 Add `--external-router-drain` to the manager and the controller chart,
  and verify the default, a negative value and a rendered value with tests
- [x] 4.4 Document the flag, the order of cleanup, foreground deletion and the
  rollback in the deployment page, and verify that the strict docs build passes

## 5. Guide and end-to-end test

- [x] 5.1 Write `docs/howto-external-router.md` with the contract, the rules for
  a router, the RBAC it needs and the proxy of task 1.1 as the example, and add
  it to `mkdocs.yaml`. Verify the documented commands on the test cluster
- [x] 5.2 Add a section "How the router finds its backends" to that page, and verify
  each command and the RBAC manifest on the test cluster. It describes:
  - one Service for production, set in the router's own configuration, and one
    per experiment, found by the label and matched by the `host` annotation;
  - two ways to reach the pods: the DNS name of the Service, or its
    EndpointSlices with only the ready addresses;
  - what plain nginx needs, as it cannot watch the Kubernetes API: a sidecar
    that writes the configuration, Lua that polls, or an existing ingress
    controller;
  - which namespaces to trust: only production's or a fixed list, because
    anyone who can create a Service with the label can attract traffic;
  - an outage of the Kubernetes API: keep the last list for less than the drain
    time, then send everything to production
- [x] 5.3 Add the external router to the Features list in `README.md`, saying that a
  proxy which Expo does not configure can divide a host's traffic while Expo
  runs, limits and ends the experiment, and that Expo cannot check the real
  share. Link the guide there, under "Pick a Traffic Backend", and in the lists
  of guides in `README.md` and `docs/index.md`. Verify that the links resolve
- [x] 5.4 Add a k3d end-to-end spec with that proxy: the share by body field, a
  live change, a removed Service, and constant requests while the experiment is
  disabled with no failed one. Verify with `make test-k3d`
- [x] 5.5 Run `make test`, `make lint` and `make test-k3d-gateway`, and verify
  that all pass and the changed lines meet the coverage target

## Workflow follow-up

- Archive `sticky-split` and `report-skipped-restore` before this change.
- Release after 0.3.0.
