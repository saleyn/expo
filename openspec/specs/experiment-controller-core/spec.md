# experiment-controller-core Specification

## Purpose

Describes the reconciliation controller that watches `Experiment` resources and
creates, updates, and deletes the underlying Deployment or StatefulSet,
ConfigMap, Service, and Ingress resources to implement the experiment.

## Requirements

### Requirement: Controller watches Experiment resources

The controller MUST watch all `Experiment` resources in all namespaces (or be
scoped to a specific namespace if installed with namespace isolation). When an
`Experiment` is created, modified, or deleted, the controller MUST reconcile the
cluster state to match the declared experiment.

#### Scenario: Controller reconciles a new experiment
- **WHEN** a user creates an `Experiment` resource
- **THEN** the controller detects it and creates the underlying workload
  (Deployment or StatefulSet) within 5 seconds

#### Scenario: Controller responds to experiment deletion
- **WHEN** a user deletes an `Experiment` resource
- **THEN** the controller detects it and removes all associated resources
  (workload, ConfigMap, Service, Ingress) within 5 seconds

### Requirement: Controller creates workload from experiment spec

For each `Experiment`, the controller MUST create a Deployment or StatefulSet
(based on `workloadType`) with:

- Name: `experiment-<experiment-name>`
- Replicas: From `spec.replicas` (default 1)
- Container image: From `spec.image` or derived from `spec.branch`
- Labels: `app.kubernetes.io/name=<baseline-app>`, `experiment=true`,
  `experiment-name=<name>`, `experiment-source=<spec-file>` (when available)
- Pod template: Based on the production workload template (if `baselineSelector`
  is provided, copied from production pods; otherwise minimal default template)

The workload MUST NOT be in the production Service endpoint pool (this is
controlled by labels and traffic mode in traffic-routing spec).

#### Scenario: Deployment experiment is created
- **WHEN** an Experiment with `workloadType: Deployment` is created
- **THEN** a Deployment named `experiment-<name>` is created with matching
  replicas and image

#### Scenario: StatefulSet experiment is created
- **WHEN** an Experiment with `workloadType: StatefulSet` is created
- **THEN** a StatefulSet named `experiment-<name>` is created with ordinal pod
  naming and matching replicas
- **AND** a headless Service `<name>-headless` gives its pods DNS names

#### Scenario: workloadType changes
- **WHEN** `workloadType` of a running Experiment changes
- **THEN** the workload of the former type is deleted

### Requirement: Controller changes only objects that belong to the experiment

The controller MUST NOT change or delete an object that the Experiment does not
own. An object belongs to the Experiment when the Experiment is its controller
owner, or when it has no controller owner and carries the Experiment's labels.

#### Scenario: A name is taken by a production object
- **WHEN** an Experiment needs a ConfigMap whose name another application's
  ConfigMap has
- **THEN** the pass fails with an error that names the object, and the object
  stays unchanged
- **AND** the object also stays when the Experiment is disabled or deleted

### Requirement: Controller creates ConfigMap for experiment config

If an `Experiment` specifies `config`, the controller MUST create a ConfigMap
named `experiment-<experiment-name>-config` in the same namespace with the
config data. The ConfigMap MUST be mounted into experiment pods as environment
variables or a volume (implementation detail per design.md).

#### Scenario: ConfigMap is created for experiment config
- **WHEN** an Experiment specifies `config: { FEATURE_FLAG: "true", LOG_LEVEL:
  "debug" }`
- **THEN** a ConfigMap named `experiment-<name>-config` is created with those
  key-value pairs

#### Scenario: No ConfigMap is created when config is empty
- **WHEN** an Experiment omits the `config` field
- **THEN** no ConfigMap is created for the experiment, and one that an earlier
  spec created is deleted

### Requirement: Controller validates single canary per host

When an `Experiment` has `traffic: split`, the controller MUST enforce that only
one experiment uses `split` mode on the same hostname at a time. If a second
experiment tries to use `split` on that hostname, the controller SHALL reject
the reconciliation and set status to `Failed` with a clear error message. The
older experiment holds the host and MUST keep running. The controller MUST
reconcile the refused experiment when the host becomes free.

#### Scenario: First canary experiment on a host succeeds
- **WHEN** an Experiment with `traffic: split` and `host: api.example.com` is
  created
- **THEN** the experiment status becomes `Running` and the canary Ingress is
  created

#### Scenario: Second canary experiment on the same host is rejected
- **WHEN** a second Experiment with `traffic: split` and `host: api.example.com`
  is created while the first is active
- **THEN** the second experiment status becomes `Failed` with message indicating
  a canary already exists on that host
- **AND** the first experiment keeps its status and its traffic

#### Scenario: The older experiment cannot use the host
- **WHEN** the older experiment on a host has a spec error or targets only other clusters
- **THEN** it does not hold the host, and the newer experiment gets its split

#### Scenario: The host becomes free
- **WHEN** the experiment that holds the host is disabled or deleted
- **THEN** the refused experiment is reconciled and its split is written

### Requirement: Controller implements TTL and automatic cleanup

If an `Experiment` specifies a `ttl`, the controller MUST track the creation
timestamp and automatically disable the experiment when the TTL expires.
Disabling an experiment (by setting `enabled: false`) triggers reconciliation to
remove its resources. An automatic disable MUST NOT change the spec, because
GitOps tools, Helm and `expo apply` would set `enabled` back to `true`.

#### Scenario: Experiment is auto-disabled after TTL
- **WHEN** an Experiment with `ttl: 24h` is created
- **THEN** after 24 hours, the controller sets `status.phase: Disabled` and leaves
  `spec.enabled` unchanged
- **AND** all associated resources (workload, ConfigMap, Service, Ingress) are
  removed

#### Scenario: The spec of an expired experiment is applied again
- **WHEN** a tool applies `enabled: true` to an Experiment whose TTL has expired
- **THEN** the experiment stays disabled

#### Scenario: The TTL is raised
- **WHEN** the `ttl` of an expired Experiment is raised beyond its age
- **THEN** the experiment runs again

#### Scenario: TTL does not trigger for experiment without ttl specified
- **WHEN** an Experiment omits the `ttl` field
- **THEN** the experiment remains active indefinitely until manually disabled

### Requirement: Controller respects cluster targeting

If an `Experiment` specifies `targetClusters`, the controller MUST only
reconcile the experiment on clusters whose name appears in that list. On
clusters not in the list, the experiment SHALL NOT be created even if the
resource exists in etcd.

#### Scenario: Experiment runs only on target clusters
- **WHEN** an Experiment specifies `targetClusters: [staging-eu, staging-us]`
  and the controller is deployed on three clusters (staging-eu, staging-us,
  production)
- **THEN** the experiment is reconciled on staging-eu and staging-us only, and
  not on production

#### Scenario: A cluster is dropped from targetClusters
- **WHEN** an Experiment running on staging-us changes `targetClusters` to
  `[staging-eu]`
- **THEN** the controller on staging-us removes the experiment's workload, split
  routing, Service and ConfigMap there, as for a disabled experiment
- **AND** the Experiment resource stays

#### Scenario: The cluster name cannot be read
- **WHEN** `CLUSTER_NAME` is unset and reading the `expo-system/cluster-info`
  ConfigMap fails with an error other than NotFound
- **THEN** the controller returns the error and retries the pass
- **AND** it removes nothing, since the failure says nothing about the cluster

### Requirement: Controller creates necessary supporting resources for traffic modes

The controller creates Service and Ingress resources based on the `traffic` mode
(details in traffic-routing spec). Resources for each traffic mode MUST be gated
by the same reconciliation condition as the workload: if an experiment is
disabled or deleted, all its supporting resources are also removed.

#### Scenario: Traffic resources are removed when experiment is disabled
- **WHEN** an Experiment with `traffic: split` is disabled (enabled: false or
  deleted)
- **THEN** the experiment Deployment/StatefulSet, ConfigMap, Service, and
  Ingress all are removed in a single reconciliation

#### Scenario: Routing cannot be removed
- **WHEN** an Experiment is disabled and removing its split routing fails
- **THEN** its workload and Service stay until the routing is removed

### Requirement: Controller enforces gating conditions consistently

All resources created for an experiment (Deployment/StatefulSet, ConfigMap,
Service, Ingress) MUST be gated by the same set of conditions: `enabled: true`
AND `targetClusters` match current cluster. No resource created for an
experiment SHALL exist if the experiment is disabled or the cluster does not
match targetClusters.

#### Scenario: Partial resource removal does not occur
- **WHEN** an experiment is disabled
- **THEN** all its resources disappear in a single reconciliation, with no
  intermediate state where some resources remain orphaned

### Requirement: Controller provides clear error reporting

When reconciliation fails (e.g., due to validation errors, conflicting
resources, permission issues), the controller MUST report the error in the
`Experiment` resource's status with a clear, actionable message that helps the
user understand and fix the issue.

#### Scenario: User sees error when canary conflicts
- **WHEN** a user creates an Experiment with `traffic: split` while another
  canary is already active on the same host
- **THEN** the Experiment status shows `phase: Failed` and message like "Cannot
  use split mode: another experiment already has canary on api.example.com"

### Requirement: Controller validates experiment naming convention

The controller MUST validate that every `Experiment` resource follows the naming
convention `experiment-dyn-*` for dynamic mode experiments. Any CR that does not
match this pattern MUST be rejected at admission time with a clear validation
error message.

#### Scenario: Valid naming convention is accepted
- **WHEN** a user creates an Experiment named `experiment-dyn-checkout-v2`
- **THEN** the resource is accepted and reconciliation proceeds

#### Scenario: Invalid naming convention is rejected
- **WHEN** a user creates an Experiment named `checkout-v2` (missing prefix)
- **THEN** the resource is rejected at admission time with error "Experiment
  name must follow convention: experiment-dyn-*"

#### Scenario: Synced mode resources are not validated as dynamic mode
- **WHEN** synced-mode resources (plain Deployments with `gitops` ownership
  label) exist in the cluster
- **THEN** they are not subjected to the `experiment-dyn-*` naming validation
  (they follow `experiment-syn-*` convention instead)

### Requirement: Controller validates cluster targeting

The controller MUST validate that the `targetClusters` list in an Experiment
spec contains only valid cluster names. If `targetClusters` contains a name that
is not in the known cluster list, the reconciliation MUST fail with a detailed
error message explaining which cluster name is invalid and listing the valid
options.

#### Scenario: Valid cluster names are accepted
- **WHEN** an Experiment specifies `targetClusters: [staging-eu, staging-us]`
  and both are configured
- **THEN** the experiment reconciles normally

#### Scenario: Invalid cluster name is rejected
- **WHEN** an Experiment specifies `targetClusters: [us-west-99]` and that
  cluster is not configured
- **THEN** reconciliation fails with status condition `SpecValid: false` and
  message "Invalid cluster name 'us-west-99'. Valid clusters: staging-eu,
  staging-us, production"

#### Scenario: Typo in cluster name is caught
- **WHEN** an Experiment specifies `targetClusters: [staging-eu-1]` but the
  configured name is `staging-eu`
- **THEN** reconciliation fails immediately with clear error about the typo

### Requirement: Controller validates baseline pod selection

If an Experiment specifies `baselineSelector`, the controller MUST validate that
at least one pod matching the selector exists before attempting to copy its
template. If no matching pods exist, reconciliation MUST fail with a clear error
indicating which labels were searched for.

#### Scenario: Valid baseline pod selection succeeds
- **WHEN** an Experiment specifies `baselineSelector: { app: my-service }` and
  production pods with that label exist
- **THEN** the template is copied and reconciliation continues

#### Scenario: No matching baseline pods causes reconciliation to fail
- **WHEN** an Experiment specifies `baselineSelector: { app: nonexistent-service
  }` and no pods match
- **THEN** reconciliation fails with status condition `SpecValid: false` and
  message "No pods found matching selector: app=nonexistent-service"

#### Scenario: Baseline pod selection is optional
- **WHEN** an Experiment omits `baselineSelector`
- **THEN** reconciliation proceeds with a minimal default pod template

### Requirement: Experiments do not write to the baseline's volumes

A pod template copied from a baseline MUST NOT keep the pod's hostname or
subdomain. A baseline pod that mounts a persistent volume claim for writing MUST
be a spec error with reason `BaselineVolumeError`, unless the manager runs with
`--allow-baseline-claims`.

#### Scenario: Baseline is a database pod
- **WHEN** the baseline pod mounts the claim `data-db-0` for writing
- **THEN** `SpecValid` is False with reason `BaselineVolumeError` and no
  workload is created

### Requirement: The experiment image goes into the application container

In a pod copied from a baseline, `image`, `config` and the Service port MUST apply to the container that the baseline pod's `kubectl.kubernetes.io/default-container` annotation names, else to the first one.

#### Scenario: A sidecar comes first
- **WHEN** the baseline pod lists `istio-proxy` before `app` and its annotation names `app`
- **THEN** the experiment image replaces the image of `app` only

### Requirement: Controller sets ControllerActive status condition

The controller MUST set a `ControllerActive` status condition on every
`Experiment` resource to signal that the controller is running and processing
it. This condition MUST be set to `true` during active reconciliation and
updated within 30 seconds of any CR change. If the controller crashes or is
restarted, the condition reflects the current state.

#### Scenario: ControllerActive reflects active reconciliation
- **WHEN** a user creates an Experiment
- **THEN** within 30 seconds, the status shows `conditions: { ControllerActive:
  true }`

#### Scenario: ControllerActive reflects controller downtime
- **WHEN** the controller pod is restarted or becomes unavailable
- **THEN** ControllerActive remains stale (not updated) and developers checking
  `kubectl describe experiment` see the condition is old, indicating the
  controller is not active

#### Scenario: ControllerActive updates on CR changes
- **WHEN** a user patches an Experiment (e.g., changes trafficPercent)
- **THEN** the ControllerActive condition is refreshed within 30 seconds

### Requirement: Controller sets SpecValid status condition

The controller MUST set a `SpecValid` status condition to report whether the
Experiment spec is valid and can be reconciled. If validation fails (invalid
traffic mode, missing host for split mode, invalid cluster name, baseline pod
not found, etc.), `SpecValid` MUST be `false` with a detailed message explaining
the specific error.

#### Scenario: Valid spec shows SpecValid true
- **WHEN** an Experiment has all required fields and passes all validation
  checks
- **THEN** status shows `conditions: { SpecValid: true }`

#### Scenario: Invalid traffic mode shows SpecValid false
- **WHEN** an Experiment specifies `traffic: drift` (invalid mode)
- **THEN** status shows `conditions: { SpecValid: false, message: "Invalid
  traffic mode 'drift': must be 'none', 'split', or 'all'" }`

#### Scenario: Missing host for split mode shows SpecValid false
- **WHEN** an Experiment has `traffic: split` but omits the `host` field
- **THEN** status shows `conditions: { SpecValid: false, message: "Traffic mode
  'split' requires 'host' field" }`

### Requirement: Controller sets ResourcesCreated status condition

The controller MUST set a `ResourcesCreated` status condition to track whether
the underlying Deployment or StatefulSet has been successfully created. If
creation is pending, `ResourcesCreated` is `false` with message "Waiting for
Deployment creation". If creation failed, the message explains why (quota
exceeded, invalid image, etc.).

#### Scenario: Pending resource creation shows ResourcesCreated false
- **WHEN** an Experiment is first created and the workload has not yet been
  created
- **THEN** status shows `conditions: { ResourcesCreated: false, message:
  "Waiting for Deployment creation" }`

#### Scenario: Successful resource creation shows ResourcesCreated true
- **WHEN** the workload is created and running
- **THEN** status shows `conditions: { ResourcesCreated: true }`

#### Scenario: Resource creation failure is reported
- **WHEN** the workload creation fails (e.g., due to quota exceeded, invalid
  image pull)
- **THEN** status shows `conditions: { ResourcesCreated: false, message:
  "Deployment creation failed: exceeded pod quota" }`

### Requirement: Controller sets TrafficRouted status condition

The controller MUST set a `TrafficRouted` status condition to track whether
traffic routing resources (Service and Ingress for split/all modes) have been
successfully created. For `traffic: none` experiments, this condition MUST be
`true` (no routing needed). For split/all modes, it reflects creation status.

#### Scenario: No traffic mode does not require routing
- **WHEN** an Experiment has `traffic: none`
- **THEN** status shows `conditions: { TrafficRouted: true }` (routing not
  required, so condition passes)

#### Scenario: Canary routing creation is tracked
- **WHEN** an Experiment with `traffic: split` is being reconciled
- **THEN** status shows `conditions: { TrafficRouted: false, message: "Waiting
  for Ingress creation" }` until the Ingress is created

#### Scenario: Canary conflict is reported in TrafficRouted
- **WHEN** a second Experiment with `traffic: split` tries to use the same host
  as an existing canary
- **THEN** status shows `conditions: { TrafficRouted: false, message: "Cannot
  create Ingress: another experiment already has canary on api.example.com" }`

### Requirement: Controller sets Ready status condition

The controller MUST set a `Ready` status condition as an aggregate signal that
the experiment is fully reconciled and working. `Ready` is `true` only when all
other conditions are satisfied: spec is valid, workload is created, traffic
routing is configured, and pod replicas are healthy.

Pod replicas are healthy when the workload's rollout of the current spec is
complete and at least the desired number of pods are ready. Pods of an earlier
revision MUST NOT count as healthy replicas of the current spec. A workload that
requests zero replicas is healthy.

The controller MUST re-evaluate `Ready` on every pass of an enabled experiment,
including a pass that stops at a failed prerequisite. When only pod health is
missing, the reason MUST be `PodsNotReady`; when another prerequisite fails, the
reason MUST be `PrerequisitesPending`. Pod health MUST NOT change `phase` or
`TrafficRouted`, with one exception: a `split` experiment with no ready pod at
all gets no split routing (see the traffic-backend spec), so it reports
`TrafficRouted=False` with reason `WorkloadNotReady` and phase `Pending`, and
`Ready` keeps the reason `PodsNotReady`, since only the pods are missing.

#### Scenario: Experiment is fully ready
- **WHEN** all previous conditions are satisfied and pod replicas are running
- **THEN** status shows `conditions: { Ready: true }`

#### Scenario: Experiment is not ready when any prerequisite fails
- **WHEN** SpecValid is `false` or ResourcesCreated is `false`
- **THEN** status shows `conditions: { Ready: false }` (reflects the first
  failing prerequisite)

#### Scenario: Experiment becomes ready after resolving validation error
- **WHEN** an Experiment starts with invalid spec, then user corrects it
- **THEN** status updates from `Ready: false` → `SpecValid: true` → `Ready:
  true` as fixes are applied

#### Scenario: Ready experiment loses a prerequisite
- **WHEN** an Experiment with `Ready: true` reconciles and TrafficRouted becomes
  `false`
- **THEN** status shows `Ready: false` with reason `PrerequisitesPending`

#### Scenario: A split experiment has no ready pod
- **WHEN** a `split` Experiment is otherwise valid and created, and none of its
  pods is ready
- **THEN** status shows `TrafficRouted: false` with reason `WorkloadNotReady`,
  phase `Pending`, and `Ready: false` with reason `PodsNotReady` and the counts
- **AND** once a pod is ready, the split is written, `TrafficRouted` becomes
  `true` and the phase `Running`, without a spec change

#### Scenario: Pods are not ready
- **WHEN** the other prerequisites are satisfied and 1 of 2 desired pods is
  ready
- **THEN** status shows `Ready: false` with reason `PodsNotReady` and a message
  with the ready and desired counts
- **AND** `Ready` becomes `true` without a spec change once both pods are ready

#### Scenario: New revision crashes while old pods still run
- **WHEN** a ready Experiment changes its image and the new pods never become
  ready, while pods of the earlier revision keep running
- **THEN** status shows `Ready: false` with reason `PodsNotReady`

### Requirement: Controller withdraws an invalid experiment from traffic

When validation of an enabled experiment fails with a spec error (cluster names,
traffic mode, image policy, traffic limit, baseline selector), the controller
MUST set phase `Failed` and `SpecValid=False`, MUST remove the experiment's
split routing, and MUST delete its workload when the workload's pods carry
baseline labels and so are in the production pool. Other workloads SHALL keep
running without traffic. The status MUST then report `trafficServing: "0%"` and
`TrafficRouted=False`, and the TTL MUST still apply. An experiment that failed
because of its baseline pods MUST be checked again at least every 30 seconds. A
failure to list baseline pods is not a spec error: the controller SHALL return
it for a retry and withdraw nothing.

#### Scenario: Baseline pods disappear under a running all-mode experiment
- **WHEN** an Experiment in `all` mode is running and its `baselineSelector`
  stops matching any pod
- **THEN** status shows `Failed` with `SpecValid=False` and reason
  `BaselineSelectorError`
- **AND** the experiment's workload is deleted, so production Services do not
  select only experiment pods
- **AND** the experiment runs again within 30 seconds of the pods' return

#### Scenario: A split experiment's spec becomes invalid
- **WHEN** a running `split` Experiment changes to an image outside the allowed
  registries
- **THEN** status shows `Failed` with reason `ImagePolicyError`
- **AND** the split routing is removed, and the workload keeps running

### Requirement: Deleting a split experiment waits for its routing cleanup

The controller MUST add the finalizer `expo.aleynikov.org/routing` to an enabled
`split` Experiment before it writes split routing for it. When such an
Experiment is deleted, the controller MUST remove its split routing, including
changes to a production `HTTPRoute`, and only then remove the finalizer. If the
cleanup fails, the finalizer MUST stay and the pass MUST be retried.

#### Scenario: A split experiment is deleted
- **WHEN** a running `split` Experiment on the gateway backend is deleted
- **THEN** the controller restores the production route
- **AND** then removes the finalizer, and Kubernetes deletes the Experiment and
  the objects it owns

#### Scenario: Cleanup fails during deletion
- **WHEN** the route write fails while a deleted `split` Experiment is finalized
- **THEN** the Experiment keeps its finalizer and the controller retries

### Requirement: Cluster policy limits what an experiment may run

The manager MAY be started with `--allowed-image-registries`,
`--max-traffic-percent` and `--drop-baseline-service-account`. A `spec.image`
that is not under one of the allowed prefixes, or a `split` experiment whose
`trafficPercent` (or the default) exceeds the cap, MUST be a spec error, with
reason `ImagePolicyError` or `TrafficLimitError`, and the admission webhook MUST
refuse it. With `--drop-baseline-service-account`, pods copied from a baseline
MUST run under the namespace's default service account with no token mounted.

#### Scenario: Image outside the allowed registries
- **WHEN** the manager allows `ghcr.io/team` and an Experiment sets `image:
  docker.io/evil/app:1`
- **THEN** admission refuses it, and the reconciler reports `SpecValid=False`
  with reason `ImagePolicyError` if it was stored

#### Scenario: Percentage above the cap
- **WHEN** the manager caps split traffic at 20 and an Experiment sets
  `trafficPercent: 50`
- **THEN** admission refuses it, and the reconciler reports `SpecValid=False`
  with reason `TrafficLimitError` if it was stored

### Requirement: Controller provides early validation in admission webhook

The controller's admission webhook MUST validate Experiment specs at admission
time before they are stored in etcd. Validation failures MUST be rejected
immediately with a clear error message. Early validation for:
- Naming convention (`experiment-dyn-*`)
- Traffic mode is one of: `none`, `split`, `all`
- If traffic mode is `split` or `all`, `host` field is required
- Workload type is one of: `Deployment`, `StatefulSet`

#### Scenario: Admission webhook rejects invalid traffic mode
- **WHEN** a user applies an Experiment with `traffic: drift`
- **THEN** kubectl rejects the resource immediately with error "Invalid value
  'drift': traffic must be 'none', 'split', or 'all'"

#### Scenario: Admission webhook rejects missing host for split mode
- **WHEN** a user applies an Experiment with `traffic: split` but no `host`
  field
- **THEN** kubectl rejects the resource immediately with error "host field is
  required when traffic mode is 'split'"

#### Scenario: Admission webhook accepts valid experiment
- **WHEN** a user applies a valid Experiment with correct naming, traffic mode,
  and all required fields
- **THEN** kubectl accepts and stores the resource

### Requirement: Admission allows updates that cannot make an experiment invalid

The admission webhook MUST check a create in full. On an update it MUST allow,
without checking the spec, an experiment that is being deleted, an update that
leaves the spec unchanged, and an update whose only change sets `enabled:
false`. The cluster policy comes from manager flags that can tighten after an
experiment is stored, and the controller's finalizer removal and the `expo
disable` write must still succeed for such an experiment.

#### Scenario: Finalizer removal on an experiment beyond a tightened policy
- **WHEN** an experiment with `trafficPercent: 50` is stored, the manager
  restarts with `--max-traffic-percent=20`, and the experiment is deleted
- **THEN** the controller's update that removes its finalizer is admitted
- **AND** the experiment is deleted

#### Scenario: Disabling an experiment beyond the policy
- **WHEN** the only change in an update of that experiment is `enabled: false`
- **THEN** the update is admitted

#### Scenario: Other changes are checked
- **WHEN** an update of that experiment changes `trafficPercent` to 60
- **THEN** the update is refused with the traffic limit message

### Requirement: Experiment names and TTLs are checked

An experiment's name MUST be at most 59 characters, or 52 for a StatefulSet, so
that the experiment Service `<name>-svc` and the StatefulSet's pod and revision
names fit in 63 characters. It MUST hold only lowercase letters, digits and `-`;
`expo lint`, the chart, and admission on create refuse any other. A name that
`expo` or the chart derives from a branch MUST meet this rule, and an image tag
derived from a branch MUST be a valid tag. A `ttl` MUST be a positive duration. `expo lint` and
the admission webhook MUST refuse a name or TTL outside these limits, admission
checking the name only on create, and the reconciler MUST report a stored one as
the spec error `NameError` or `TTLError` and withdraw the experiment from
traffic.

#### Scenario: Misspelled TTL
- **WHEN** an experiment is stored with `ttl: 7days`
- **THEN** `SpecValid` is False with reason `TTLError`
- **AND** the experiment does not run without expiry

#### Scenario: Branch with characters that a name cannot hold
- **WHEN** `expo create feature/JIRA-12_fix` runs
- **THEN** the experiment is named `experiment-dyn-jira-12-fix`
- **AND** its default image tag is `feature-JIRA-12_fix`

#### Scenario: TTL ends while the experiment waits
- **WHEN** the TTL of an experiment ends while it is `Pending` or `Failed`
- **THEN** the experiment is stopped within about one minute

#### Scenario: Name too long
- **WHEN** an experiment named with 60 characters is created with admission
  installed
- **THEN** admission refuses it with a message naming the limit of 59

### Requirement: Git webhook server reads each provider's payloads

The git webhook server MUST decode GitHub push and pull request events, GitLab
Push Hook and Merge Request Hook events, and Gitea push, delete and pull request
events, each in the provider's own format. A deleting push MUST be recognized by
GitHub's `deleted` flag or an all-zero `after` commit. The server MUST refuse a
body over 25 MiB before reading more of it, MUST limit the memory that all
bodies hold together and the time that a request may take to arrive, and MUST run
on every replica.

#### Scenario: Many large uploads without a valid signature
- **WHEN** clients hold more parallel uploads open than the total allows
- **THEN** further requests are answered with status 503
- **AND** the manager keeps running

#### Scenario: Delivery to a standby replica
- **WHEN** the manager runs two replicas and a delivery reaches the replica that
  is not the leader
- **THEN** that replica handles the delivery

#### Scenario: The API server is briefly unavailable
- **WHEN** disabling an experiment fails with a transient API server error
- **THEN** the server retries it before it answers the delivery
- **AND** when the disable still fails, the server answers with status 500

### Requirement: Git webhook events reach only the experiments they concern

A merge request or pull request MUST disable experiments with `disableOnMerge`
only when it was merged. An event MUST reach only experiments whose `branch` is
its branch and whose `repository` and `gitProvider`, when set, match the event.
The merge of a pull request from a fork MUST NOT disable any experiment.

#### Scenario: Merge from a fork
- **WHEN** a pull request from branch `feature/x` of a fork is merged
- **THEN** an experiment of this repository's branch `feature/x` stays enabled

#### Scenario: GitLab branch deletion
- **WHEN** GitLab sends a Push Hook for `refs/heads/feature/x` with an all-zero
  `after` commit
- **THEN** experiments of branch `feature/x` are disabled

#### Scenario: Pull request closed without merging
- **WHEN** GitHub sends a `pull_request` event with action `closed` and `merged:
  false`
- **THEN** no experiment is disabled

#### Scenario: Branch of the same name in another repository
- **WHEN** an experiment sets `repository: team/shop` and branch `feature/x` is
  deleted in `team/billing`
- **THEN** the experiment stays enabled

### Requirement: A git event stops an experiment until it is restarted

The git webhook server MUST record the event in `status.autoDisabled` and MUST NOT
change the spec. The record MUST stop the experiment until a user restarts it with
`expo enable`, sets `enabled: false`, or changes `branch`.

#### Scenario: The spec is applied again after a merge
- **WHEN** a merge stopped an experiment and a tool applies `enabled: true`
- **THEN** the experiment stays disabled

#### Scenario: Restart after a merge
- **WHEN** a user runs `expo enable` for that experiment
- **THEN** its workload is created again and `status.autoDisabled` is removed

### Requirement: The nginx canary follows the production Ingress

The controller does not watch production Ingresses, so it MUST reconcile a
`split` experiment on the nginx backend at least every 30 seconds, to keep the
class and paths of its canary Ingress equal to production's. It MUST report
`TrafficRouted=False` with reason `NoMatchingIngress` and phase `Failed` while no
production Ingress serves the host, since ingress-nginx then splits nothing.

#### Scenario: Host without a production Ingress
- **WHEN** an experiment's `host` is one that no production Ingress serves
- **THEN** the experiment is `Failed` with reason `NoMatchingIngress`
- **AND** within 30 seconds of the creation of such an Ingress it is `Running`

#### Scenario: A production Ingress gets a new path
- **WHEN** a path is added to the production Ingress of a running experiment's
  host
- **THEN** within 30 seconds the canary Ingress has that path

### Requirement: All-mode experiments are rechecked periodically

The controller does not watch baseline pods, so it MUST reconcile an experiment
in `all` mode at least every 30 seconds, to withdraw it when its baseline pods
are gone.

#### Scenario: Baseline scaled to zero
- **WHEN** the production pods of a running `all`-mode experiment are scaled to
  zero
- **THEN** within 30 seconds `SpecValid` is False with reason
  `BaselineSelectorError` and the experiment's workload is deleted
