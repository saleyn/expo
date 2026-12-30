# Troubleshooting Guide

Solutions to common issues when using Expo.

## Experiment Status Issues

### Experiment stuck in Pending

**Symptom:** Experiment shows `status.phase = Pending` but nothing progresses

**Check 1: Controller is running**
```bash
kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# Check logs for errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i error
```

**Check 2: RBAC permissions**
```bash
# Verify service account permissions
kubectl auth can-i create deployments \
  --as=system:serviceaccount:expo-system:expo-controller-manager
```

**Check 3: Resource constraints**
```bash
# Check if pod has sufficient resources
kubectl describe experiment <name> -n <namespace>

# Look for events indicating resource issues
kubectl get events -n <namespace> | grep experiment
```

**Solution:**
- Restart controller: `kubectl rollout restart deployment/expo-controller-manager -n expo-system`
- Check cluster resources: `kubectl top nodes`
- Increase controller resources if needed

### Experiment in Failed state

**Symptom:** Experiment shows `status.phase = Failed` with error message

**Common causes and solutions:**

```bash
# 1. Check the error message
kubectl get experiment <name> -o jsonpath='{.status.message}'

# 2. Check conditions for details
kubectl get experiment <name> -o jsonpath='{.status.conditions}'

# 3. Check if ConfigMap creation failed
kubectl get configmap <name>-config
```

**ConfigMap creation failed**
- Check config size: 1MB limit per ConfigMap
- Check for invalid YAML in `config` field
- Verify namespace exists

**Deployment/StatefulSet creation failed**
- Read the error in the `ResourcesCreated` condition: `kubectl describe experiment <name>`
- Verify ServiceAccount has pod creation permissions
- Check for resource quota issues

**Traffic routing failed**
- Read the reason: [TrafficRouted Condition Issues](#trafficrouted-condition-issues)
- On the nginx backend, verify that ingress-nginx is installed,
  `kubectl get deployment -n ingress-nginx`, and that a production Ingress serves
  the host, `kubectl get ingress -A | grep <host>`
- On the gateway backend, see
  [Split not applied on the gateway backend](#split-not-applied-on-the-gateway-backend)
- Verify traffic mode is valid (none/split)

### Pods not getting ready

**Symptom:** Experiment shows `status.podsReady = 0/X` for extended period, or
`Ready` stays `False` with reason `PodsNotReady`

**Check pod status**
```bash
# List experiment pods
kubectl get pod -l experiment-name=<experiment-name>

# Check pod events
kubectl describe pod -l experiment-name=<experiment-name>

# Check pod logs
kubectl logs -l experiment-name=<experiment-name> --tail=50
```

**Common issues:**

| Issue | Solution |
|-------|----------|
| ImagePullBackOff | Verify image exists and is accessible |
| CrashLoopBackOff | Check application logs, fix configuration |
| Pending | Insufficient resources, check node capacity |
| NodeNotReady | Check node status: `kubectl get nodes` |
| NetworkPolicy | Verify network policies allow pod creation |

## Traffic Routing Issues

### Canary traffic not splitting

**Symptom:** All traffic goes to production, experiment gets 0%

**Check Service creation**
```bash
# Verify service was created
kubectl get svc <name>-svc

# Check service endpoints
kubectl get endpoints <name>-svc
```

**Check Ingress**
```bash
# Verify ingress was created
kubectl get ingress <name>-canary

# Check NGINX annotations
kubectl get ingress <name>-canary -o yaml | grep -A5 canary
```

**Check NGINX Ingress Controller**
```bash
# Verify NGINX is running
kubectl get deployment -n ingress-nginx

# Check NGINX logs for routing errors
kubectl logs -n ingress-nginx -l app.kubernetes.io/name=ingress-nginx
```

**Solution:**
- Ensure traffic mode is set to `split`: `kubectl get experiment <name> -o jsonpath='{.spec.traffic}'`
- Verify host name matches: `kubectl get ingress -A | grep <host>`. When `TrafficRouted` has the reason `NoMatchingIngress`, no production Ingress serves the experiment's `host`. Correct the host or create the Ingress; the controller looks again every 30 seconds
- Increase traffic percentage: `expo set-traffic <name> --percent 20`. More than
  that needs a higher [traffic budget of the host](api.md#traffic-budget-of-a-host)

### Split waits for a ready pod

**Symptom:** The experiment is `Pending`, `TrafficRouted` is `False` with
reason `WorkloadNotReady`, and `Ready` reads `PodsNotReady`.

The controller writes no canary Ingress and no route weights until at least one
pod of the experiment is ready, because its Service would fail every request
it got. It removes them again if every pod stops being ready.

```bash
kubectl get pods -l experiment-name=<name>
kubectl describe pod -l experiment-name=<name>
```

**Solution:** fix whatever keeps the pods from becoming ready: an image that
does not pull, a crash, or a readiness probe that fails. The split appears on
the next pass after a pod is ready, with no change to the Experiment.

### Split not applied on the gateway backend

**Symptom:** `TrafficRouted` is `False` with reason `NoMatchingRoute`,
`ParentNotAccepted`, `ParentNotProgrammed`, `CRDsMissing` or `TrafficConfigError`.

```bash
# The message names the problem
kubectl get experiment <name> -o jsonpath='{.status.conditions[?(@.type=="TrafficRouted")].message}'

# The routes that list the host
kubectl get httproute -o custom-columns=NAME:.metadata.name,HOSTS:.spec.hostnames,ROLE:.metadata.annotations.expo\.aleynikov\.org/tag-role

# The route and parent Gateway the controller examined
kubectl get experiment <name> -o jsonpath='{.status.traffic}'
```

**Solution:**
- `NoMatchingRoute`: add the experiment's host to the production `HTTPRoute` in
  the same namespace.
- `ParentNotAccepted`: the experiment is `Pending`, and the route keeps its
  platform rules until its Gateway accepts it. Check that the Gateway in
  `parentRefs` exists and allows the route, and read the reason with
  `kubectl describe httproute <route>`.
- `ParentNotProgrammed`: the Gateway accepts the route but is not `Programmed`,
  or the listener named by `sectionName` is not. Check the Gateway's status
  conditions and its listeners' conditions with `kubectl describe gateway`.
- `CRDsMissing`: install the Gateway API CRDs again.
- Keep exactly one `HTTPRoute` per host, not counting routes marked
  `expo.aleynikov.org/tag-role: internal`.
- If the message names Gateway API limits, reduce the route's rules or weights.
- With `experimentGroup`, follow the message table in the
  [tag propagation guide](tag-propagation.md#troubleshooting): it covers the
  manager flag, the route roles, the edge strip and the internal route.

### Production weights are wrong after an experiment

Someone changed the production `HTTPRoute` while the experiment was on it. Read what
was not put back:

```bash
kubectl get experiment <name> -n <namespace> \
  -o jsonpath='{.status.conditions[?(@.type=="RestoreSkipped")].message}{"\n"}'
```

Then set the weights of that rule by hand. An empty line means that nothing was
skipped. See
[What happens to the route when an experiment ends](howto-gateway-backend.md#what-happens-to-the-route-when-an-experiment-ends).

### Tagged requests reach production

**Symptom:** Requests selected at the edge reach the experiment of the first
service, but production of the next one.

**Cause:** A hop between them did not forward `baggage`, or did not set
`x-expo-group` from it. The internal route matches the header only.

**Solution:** Make each service copy `baggage` and set `x-expo-group` on its
outgoing calls, or let the mesh do it. Check the
[propagation coverage](metrics.md#propagation-coverage-emitted-by-the-app-or-the-mesh)
to find the hop that drops the tag.

## Cleanup and TTL Issues

### Experiment not cleaning up after TTL

**Symptom:** Experiment past TTL expiration but still running

**Check 1: TTL Configuration**
```bash
# Verify TTL is set
kubectl get experiment <name> -o jsonpath='{.spec.ttl}'

# Check creation time
kubectl get experiment <name> -o jsonpath='{.metadata.creationTimestamp}'

# Calculate if expired
# TTL + creationTime = expiration time
```

**Check 2: Controller is processing TTL**
```bash
# Check logs for TTL handling
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i ttl
```

**Check 3: Experiment enabled status**
```bash
# The end of the TTL sets the phase to Disabled. spec.enabled stays as applied.
kubectl get experiment <name> -o jsonpath='{.status.phase}: {.status.message}'
```

**Solution:**
- Restart controller: `kubectl rollout restart deployment/expo-controller-manager -n expo-system`
- Manually disable: `expo disable <name> --force`
- Check controller logs for errors

### Experiment stays Disabled although enabled is true

Expo stopped it: its TTL ended, or its branch was merged or deleted. The message
says which, and `expo list` shows `no` under `ENABLED`:

```bash
kubectl get experiment <name> -o jsonpath='{.status.message}'
```

- **TTL ended:** raise `ttl`, which counts from the creation, or delete the
  experiment and apply it again.
- **Branch merged or deleted:** run `expo enable <name>`. From Git, apply
  `enabled: false`, wait for the sync, then apply `enabled: true`.

An experiment that an earlier release stopped has `enabled: false` in its spec.
Set it to `true`, or run `expo enable <name>`, to start it.

### Resources not being deleted on disable

**Symptom:** Set `enabled: false` but pods/services still exist

**Check 1: Confirm disabled**
```bash
kubectl get experiment <name> -o jsonpath='{.spec.enabled}'
```

**Check 2: Check cleanup status**
```bash
# Look for cleanup message
kubectl get experiment <name> -o jsonpath='{.status.message}'
```

**Check 3: Manual verification**
```bash
# List all experiment resources
kubectl get pod,svc,ingress,configmap,deployment,statefulset \
  -l experiment-name=<name>
```

**Solution:**
- Force delete resources:
  `kubectl delete deployment,statefulset,service,ingress,configmap -l experiment-name=<name>`
- Check for finalizers blocking deletion: `kubectl get experiment <name> -o jsonpath='{.metadata.finalizers}'`.
  A split experiment carries `expo.aleynikov.org/routing` until the controller
  has undone its routing. If the controller is running, its logs say why the
  cleanup fails. If it was uninstalled, restore the production route by hand and
  remove the finalizer:
  `kubectl patch experiment <name> --type=merge -p '{"metadata":{"finalizers":null}}'`
- Restart controller and try again

## Webhook Issues

### Webhook events not being received

**Symptom:** Branch deleted but experiment not disabled

**Check 1: Git provider webhook**
```bash
# GitHub: Settings → Webhooks → Recent Deliveries
# GitLab: Settings → Webhooks → Edit → Recent events
# Gitea: Repository → Settings → Webhooks

# Look for failed deliveries (red X)
```

**Check 2: Controller webhook endpoint**
```bash
# Verify the git webhook Service exists (see the deployment guide for Helm)
kubectl get svc -n expo-system git-webhook-service

# Test the server directly; it speaks plain HTTP
kubectl port-forward -n expo-system svc/git-webhook-service 8444:80
curl http://localhost:8444/health
```

**Check 3: Controller logs**
```bash
# Look for webhook errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  | grep -i webhook

# Debug logging is the default (--zap-log-level=debug); if it was raised,
# see Logging in the deployment guide
```

**Check 4: The event reaches the experiment**

An event that arrives and is accepted still disables only experiments whose
`branch` is the event's branch and whose `repository` and `gitProvider`, when
set, match the event. A pull request closed without merging disables nothing,
and Gitea reports a deleted branch only when delete events are enabled on the
webhook. See [Webhook Setup](webhook-setup.md#which-experiments-an-event-reaches).

**Solution:**
- Verify webhook URL in git provider matches service endpoint
- Check firewall/network policies allow external access
- Regenerate webhook secret if needed
- Test webhook delivery manually from git provider

### Webhook signature verification failing

**Symptom:** Webhook received but events ignored (401 Unauthorized)

**Check webhook secret**
```bash
# Get current secret
kubectl get secret -n expo-system github-webhook-secret \
  -o jsonpath='{.data.secret}' | base64 -d
```

**Compare with git provider**
- GitHub: Settings → Webhooks → Your webhook → Secret
- GitLab: Settings → Webhooks → Secret token
- Gitea: Repository → Settings → Webhooks → Secret

**If mismatch:**
```bash
# Regenerate secret
kubectl delete secret -n expo-system github-webhook-secret
kubectl create secret generic github-webhook-secret \
  --from-literal=secret=$(openssl rand -hex 32) \
  -n expo-system

# Update git provider with new secret
```

## Performance Issues

### High CPU/Memory usage

**Symptom:** Controller pod consuming excessive resources

**Check resource usage**
```bash
# View current usage
kubectl top pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# View over time
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep -i 'memory\|cpu'
```

**Check for excessive reconciliation**
```bash
# Count reconciliations
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep -c 'Reconciling Experiment'
```

**Common causes:**
- Too many experiments (> 1000) - consider sharding
- Tight reconciliation loops - check for conflicting experiments
- Large ConfigMaps - consolidate configuration
- Memory leaks - check controller version

**Solution:**
```bash
# Increase resource limits
kubectl set resources deployment/expo-controller-manager \
  -n expo-system \
  --limits=cpu=2,memory=2Gi \
  --requests=cpu=500m,memory=512Mi

# Check for newer controller version
# Delete problematic experiments to reduce load
```

### Slow experiment creation

**Symptom:** Takes > 30 seconds for experiment to reach Running status

**Check reconciliation time**
```bash
# Time between creation and Running
kubectl get event -n <namespace> | grep experiment
```

**Check for bottlenecks**
```bash
# - ConfigMap creation speed
# - Deployment/StatefulSet creation
# - Ingress creation (for split mode)

# Measure each step in logs
kubectl logs -n expo-system deployment/expo-controller-manager | tail -100
```

**Solution:**
- Reduce ConfigMap data size
- Remove unnecessary traffic modes
- Scale up controller resources
- Check cluster resource availability

## Status Condition Troubleshooting

### SpecValid Condition Issues

The `SpecValid` condition indicates whether the experiment specification passes all validation checks. When SpecValid=false, check the reason field for specific guidance.

#### Cluster Targeting Error

**Symptom:** `SpecValid=false` with reason `ClusterTargetingError`

**Error message example:**
```
invalid cluster name 'staging-usa'; valid clusters: staging-eu, staging-us, production
```

**Root cause:** `targetClusters` has a name that is not in the manager's list,
`--valid-cluster-names`. Usually it is a typo.

**Solution:** correct the name, or add the cluster to the flag of every controller;
see [Reject unknown names](howto-multi-cluster.md#3-reject-unknown-names-recommended).

```bash
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"targetClusters":["staging-us"]}}'
```

An experiment whose list has only valid names, but not this cluster, is not an
error; see [The experiment does not run in this cluster](#the-experiment-does-not-run-in-this-cluster).

#### Image Policy or Traffic Limit Error

**Symptom:** `SpecValid=false` with reason `ImagePolicyError` or
`TrafficLimitError`.

**Root cause:** The manager runs with `--allowed-image-registries` and `image`
is under none of them, or with `--max-traffic-percent` and `trafficPercent` is
above it. The message names the allowed registries or the limit.

**Solution:** use an image from an allowed registry, or lower
`trafficPercent`. Admission refuses both when it is enabled. As for every spec
error, the experiment's split routing is removed until the spec is fixed.

#### TTL or Name Error

**Symptom:** `SpecValid=false` with reason `TTLError` or `NameError`.

**Root cause:** `ttl` is not a positive duration, such as `7days` or `-1h`, or
the name is longer than 59 characters, 52 for a StatefulSet, so the experiment
Service or the StatefulSet's pod names would exceed 63 characters.

A name with other characters than lowercase letters, digits and `-` is refused by
admission, `expo lint` and the chart. Without them, an experiment with a `.` in
its name is stored, but its Service cannot be created.

**Solution:** set `ttl` to a value such as `7d`, `48h` or `1h30m`. A name
cannot change, so recreate the experiment under a shorter name. Admission
refuses both when it is enabled, and `expo lint` reports them.

#### Baseline Volume Error

**Symptom:** `SpecValid=false` with reason `BaselineVolumeError`.

**Root cause:** The baseline pod mounts a persistent volume claim for writing.
The experiment copies that pod, so it would write to production's data.

**Solution:** leave out `baselineSelector` and set `image`, or select a baseline
without such a claim. When sharing the claim is intended, start the manager
with `--allow-baseline-claims`.

The same reason is reported when `config` is set and the baseline container
already mounts a volume at `/etc/config`. Remove `config`, or select another
baseline.

#### Baseline Selector Error

**Symptom:** `SpecValid=false` with reason `BaselineSelectorError`

**Error message example:**
```
no pods found matching baseline selector: map[app:nonexistent]
```

**Root cause:** The `baselineSelector` label selector doesn't match any existing pods in the cluster.

A running experiment that hits this error, for example because the production
pods were relabelled or scaled to zero, loses its split routing,
and its workload keeps running. It is checked again every 30 seconds and recovers by itself
when matching pods are back.

**Solution 1: Verify production pods exist with matching labels**
```bash
# Find pods in the target namespace
kubectl get pods -n <namespace> --show-labels | head -20

# Check what labels exist
kubectl get pods -n <namespace> -o jsonpath='{.items[0].metadata.labels}' | jq .
```

**Solution 2: Update baselineSelector to match production pods**
```bash
# Example: If production pods have label app=api
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"baselineSelector":{"app":"api"}}}'
```

**Solution 3: Remove baselineSelector if not needed**
```bash
# baselineSelector is optional; if you don't need template copying, remove it
# (null removes the field; an empty map would leave the existing labels in place)
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"baselineSelector":null}}'
```

**Debug: Find correct selector**
```bash
# Get labels from production deployment
kubectl get deployment <prod-deployment> -o yaml | grep -A5 "selector:"

# Use those labels in baselineSelector
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"baselineSelector":<those-labels>}}'
```

### ResourcesCreated Condition Issues

**Symptom:** `ResourcesCreated=false` with reason `WorkloadError`

**Error message example:**
```
Failed to create workload: deployments.apps "experiment-dyn-checkout-v2" is forbidden: exceeded quota: compute
```

**Common causes:**

| Issue | Solution |
|-------|----------|
| Object quota exceeded | Check the quota: `kubectl describe resourcequota -n <namespace>` |
| An admission policy of the cluster refuses the workload | Read the message, and change the spec or the policy |
| An object with the name belongs to something else | See "... exists and does not belong to this experiment" below |

An image that cannot be pulled, or a pod that finds no node, does not show here: the
workload exists, and `Ready` is `False` with reason `PodsNotReady`. See
[Pods not getting ready](#pods-not-getting-ready).

**Debug:**
```bash
# Check deployment for detailed errors
kubectl describe deployment <name> -n <namespace>

# Check the events of the namespace
kubectl get events -n <namespace> --sort-by=.lastTimestamp
```

### TrafficRouted Condition Issues

**Symptom:** `TrafficRouted=false` with reason `HostBudgetExceeded`

**Error message example:**
```
Host api.example.com has 15% of its 20% traffic budget in use; this experiment needs 10%
```

**Root cause:** The `split` experiments on a hostname get at most 20% of its
traffic together, unless its operator or the cluster's default allows more. This
experiment's `trafficPercent` would take the total over that. It gets no traffic,
also when it had a smaller share before the change. When one of the others is
disabled, deleted, moved to another host or fails with a spec error, this one
starts by itself. An experiment that targets only other clusters adds nothing to
the budget here. When the message ends with `is not a whole number from 0 to
100`, the operator's annotation is invalid and is ignored.

**Solution:**
```bash
# List the split experiments on the host, with their shares
kubectl get experiments -n <namespace> \
  -o custom-columns=NAME:.metadata.name,HOST:.spec.host,PERCENT:.spec.trafficPercent,PHASE:.status.phase

# Either:
# 1. Lower the share of this experiment, so the total fits the budget
expo set-traffic <name> -n <namespace> --percent 5

# 2. Use a different hostname
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"host":"api-new.example.com"}}'

# 3. Disable another experiment on the host, or wait until it ends
expo disable <other-name> -n <namespace>

# 4. As the operator of the application, allow more on its production object
#    nginx backend:
kubectl annotate ingress <production-ingress> -n <namespace> \
  expo.aleynikov.org/max-traffic-percent=50
#    gateway backend:
kubectl annotate httproute <production-route> -n <namespace> \
  expo.aleynikov.org/max-traffic-percent=50
```

**Symptom:** `TrafficRouted=false` with reason `SplitterNotReady`

**Root cause:** Several experiments share the host under the nginx backend, and
no pod of the splitter that divides the traffic among them is ready. This is
normal for the few seconds in which the splitter starts, or rolls out a split that
includes a new experiment; the message says which. If it lasts, the pods
cannot start, for example because the cluster cannot pull `nginx:stable-alpine`.

**Solution:**
```bash
kubectl get deployments,pods -n <namespace> -l expo.aleynikov.org/split-host
kubectl describe pods -n <namespace> -l expo.aleynikov.org/split-host
```

## Common Error Messages

### "... exists and does not belong to this experiment"

**Cause:** Something else created an object with a name that the experiment
needs, such as `<name>-svc`. Expo does not take over or delete objects that it
did not create.

**Solution:** rename or remove that object, or recreate the experiment under
another name.

### "Host ... has N% of its 20% traffic budget in use"

**Cause:** The split experiments on this hostname, with this experiment's
`trafficPercent`, would take the host over its budget, 20% by default.

**Solution:** see [TrafficRouted Condition Issues](#trafficrouted-condition-issues).

### "Failed to reconcile ConfigMap"

**Cause:** ConfigMap size > 1MB, or invalid data

**Solution:**
```bash
# Reduce config size
# Split large configs across multiple ConfigMaps
# Remove unnecessary keys

# Check actual size
kubectl get experiment <name> -o yaml | \
  grep -A50 'config:' | wc -c
```

### The experiment does not run in this cluster

**Symptom:** The Experiment exists, but has no workload here. The manager logs
`Skipping experiment` at debug level, with the reason
`experiment does not target this cluster`.

**Cause:** `targetClusters` does not name this cluster.

When a change to `targetClusters` drops this cluster, the controller here
removes what the experiment ran: its workload, routing, Service and ConfigMap.

**Solution:**
```bash
# The name of this cluster; without the ConfigMap it is default-cluster
kubectl get configmap -n expo-system cluster-info -o jsonpath='{.data.cluster-name}'

# The clusters that the experiment targets
kubectl get experiment <name> -n <namespace> -o jsonpath='{.spec.targetClusters}'

# Add this cluster to the list
kubectl patch experiment <name> -n <namespace> --type=json \
  -p='[{"op":"add","path":"/spec/targetClusters/-","value":"<cluster-name>"}]'

# Or let the experiment run in every cluster
kubectl patch experiment <name> -n <namespace> --type merge \
  -p='{"spec":{"targetClusters":[]}}'
```

## Getting Help

### Collect diagnostics

```bash
#!/bin/bash
# Collect debugging information
mkdir expo-diagnostics

# Controller state
kubectl get all -n expo-system -o yaml > expo-diagnostics/controller.yaml

# Experiment state
kubectl get experiments -A -o yaml > expo-diagnostics/experiments.yaml

# Recent events
kubectl get events -A --sort-by='.lastTimestamp' \
  > expo-diagnostics/events.txt

# Controller logs
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  --tail=1000 > expo-diagnostics/controller-logs.txt

# Webhook logs if available
kubectl logs -n expo-system deployment/expo-controller-manager \
  | grep webhook > expo-diagnostics/webhook-logs.txt

tar czf expo-diagnostics.tar.gz expo-diagnostics/
```

### Enable debug logging

The manager logs at `debug` level by default. If `--zap-log-level` was raised,
lower it again through `manager.args`, as
[Logging](deployment.md#logging) shows, then reproduce the issue and collect
the logs:

```bash
kubectl logs -n expo-system deployment/expo-controller-manager
```

### Report issues

Include:
- Experiment YAML
- Controller logs (last 1000 lines)
- Status conditions
- Kubernetes version
- Expo version

---

## Dual-Mode Experiments

### Synced-mode experiment not responding to live traffic patches

**Symptom:** You patch `trafficPercent` on a synced-mode experiment but traffic doesn't change

**Root cause:** Synced mode is Git-driven. Traffic configuration is static and controlled by Git commits, not by Expo. This is by design to maintain Git as the single source of truth.

**Check the mode:**
```bash
# A synced experiment has no Experiment object, only a Deployment or StatefulSet
kubectl get experiment experiment-dyn-<name> -n <namespace>
kubectl get deployment,statefulset -n <namespace> -l experiment-name=experiment-syn-<name>
# or in the values file
grep "mode:" experiments/my-exp.yaml config/globals.yaml
```

**If `mode: synced`:**
Traffic changes require a Git commit. You cannot adjust traffic dynamically in synced mode.

**Solution:**
1. **For real-time control:** Switch to `mode: dynamic`
   ```yaml
   # experiments/my-exp.yaml
   - name: checkout-v2
     mode: dynamic          # Changed from synced
     traffic: split
     trafficPercent: 10
   ```

2. **To use Git control:** Make a Git commit to change traffic
   ```bash
   # Edit experiments/my-exp.yaml
   # Change: trafficPercent: 10 → trafficPercent: 20
   git commit -am "Increase experiment traffic to 20%"
   git push origin feature/checkout-v2
   # GitOps tool syncs automatically
   ```

**Prevention:**
Use `expo lint` to validate mode compatibility:
```bash
expo lint examples/experiments/

# Warns about non-default trafficPercent in synced mode:
# "spec.trafficPercent is static in synced mode; to adjust traffic dial live, use mode: dynamic"
```

### TTL field ignored in synced mode

**Symptom:** You set `ttl: "7d"` on a synced experiment, but it doesn't auto-cleanup

**Root cause:** TTL is a dynamic feature, only supported in `mode: dynamic`. In synced mode, Git owns the lifecycle and cleanup must happen through Git removal.

**Check the mode:**
```bash
grep -A 5 "mode:" experiments/my-exp.yaml
```

**If `mode: synced` with TTL:**
TTL is ignored. The experiment will not auto-cleanup.

**Solution:**
1. **For automatic cleanup:** Switch to `mode: dynamic`
   ```yaml
   # experiments/my-exp.yaml
   - name: checkout-v2
     mode: dynamic          # Changed from synced
     ttl: "7d"             # Now respected
   ```

2. **For Git-based control:** Remove TTL and manage via Git
   ```yaml
   # experiments/my-exp.yaml
   - name: checkout-v2
     mode: synced
     # Remove: ttl: "7d"
   ```
   Then delete the experiment config from Git when done.

**Prevention:**
Run `expo lint` before committing:
```bash
expo lint examples/experiments/

# Warns about TTL in synced mode:
# "spec.ttl is ignored in synced mode (Git owns expiry, not Expo)"
```

### Sticky split not routed

**Symptom:** An experiment with `splitBy: user` has `TrafficRouted=false`.

| Reason and message | Fix |
|---|---|
| `TrafficConfigError`, `needs the annotation expo.aleynikov.org/edge-buckets` | Set up the edge, then annotate the route. See [Split by user](howto-pin-users.md#split-by-user) |
| `SplitByConflict`, `experiment ... divides host ... by request` | Use the same `splitBy` on the host, set `trafficPercent: 0`, or wait until the other one ends |
| `TrafficConfigError`, `only N of the M user buckets ... are free` | Lower the percentage, or stop an experiment that waits for its pods and holds buckets |

**It is routed, but every user gets production:** the edge sets no bucket. Send a
request with `Sec-Fetch-Mode: navigate` and check that the response sets the cookie
`expo-bucket`.

**The host answers every request with status 500** after you installed
`expo-edge-buckets`: Envoy Gateway does not allow Lua. Uninstall the chart, then
follow [the steps](howto-pin-users.md#set-it-up-with-envoy-gateway) in order.

### External router

**Symptom:** An experiment with `router: external` has `TrafficRouted=false`.

| Reason and message | Fix |
|---|---|
| `RouterConflict`, `experiment ... takes its share of host ... through the ...` | Use the same `router` for every experiment on the host, set `trafficPercent: 0`, or wait until the other one ends |
| `HostBudgetExceeded` | Lower the share, or raise the [budget of the host](api.md#traffic-budget-of-a-host) |
| `TrafficConfigError`, `... cannot be set with router: external` | Remove the field. The external router makes this choice |
| `WorkloadNotReady` | The share is 0 until a pod is ready |

**It is `Delegated`, but the experiment gets no requests:** Expo has published the share, so
look at your proxy. Check that it may read the Service, and that the host and the share are
what it expects:

```bash
kubectl auth can-i list services -n <namespace> \
  --as=system:serviceaccount:<namespace>:<service account of the proxy>
kubectl get services -n <namespace> -l expo.aleynikov.org/router=external \
  -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.metadata.annotations}{"\n"}{end}'
```

**Requests fail when the experiment ends:** the proxy needs longer than the drain time to
notice, or the Experiment was deleted in the foreground. See
[When an experiment ends](howto-external-router.md#when-an-experiment-ends).

**The pods of a disabled experiment keep running:** they stay for the drain time, 30
seconds by default.

### experimentGroup ignored in synced mode

**Symptom:** A synced experiment sets `experimentGroup`, but no tag routing
appears.

**Cause:** Synced experiments are plain objects with no controller behind them,
so nothing sets up the group's routes. The chart does not render the key.

**Solution:** Use `mode: dynamic` for grouped experiments. `expo lint` warns:
`spec.experimentGroup is ignored in synced mode (tag propagation needs the controller)`.

### Mode mismatch causing resource conflicts

**Symptom:** Same experiment running in both synced and dynamic modes, causing duplicate resources

**Root cause:** If you deploy the same experiment as both a Helm-rendered synced resource AND as an Experiment CR, you'll have duplicate pods.

**Check for duplicates:**
```bash
# List all experiment resources
kubectl get pod,deployment,statefulset,experiment -A | grep -E 'experiment-(syn|dyn)-<name>'

# Should see EITHER:
# - Deployment with experiment-syn- prefix (synced), OR
# - Experiment CR + Deployment with experiment-dyn- prefix (dynamic)
# Not both!
```

**Solution:**
1. **Choose one mode per experiment**
   - Remove the synced version from Git if using dynamic
   - Delete the Experiment CR if using synced

2. **If you need both modes (hybrid):**
   Use different experiment names:
   ```yaml
   # experiments/checkout.yaml
   # Default mode for experiments without explicit mode
   globals:
     mode: synced

   experiments:
     # Synced: Git manages this
     - name: checkout-v2-stable
       branch: feature/checkout
       mode: synced

     # Dynamic: Expo manages this
     - name: checkout-v2-test
       branch: feature/checkout
       mode: dynamic
   ```
   The prefixes already keep the objects apart, so one name would work too. Distinct
   names make it clear which is which.

**Prevention:**
Name experiments distinctly per mode if running both:
- Synced experiments: `<feature>-stable`, `<feature>-prod`
- Dynamic experiments: `<feature>-test`, `<feature>-canary`

---

## See Also

- [Deployment Guide](deployment.md) - Setup help
- [CLI Reference](cli.md) - Command usage
- [Best Practices](best-practices.md) - Prevention strategies
- [Dual-Mode Guide](helm-templating-dual-mode.md) - Mode configuration details
