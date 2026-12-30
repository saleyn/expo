# Switch to the Gateway API Backend

Split experiments run on ingress-nginx by default: the controller creates a
canary Ingress next to the production one. On the `gateway` backend it weights
the production Gateway API `HTTPRoute` instead. Experiment files stay the same.
This guide moves a cluster to the gateway backend.

## Before you start

- The controller is installed; see [Deployment](deployment.md).
- You can change the manager's flags: its Helm values, or
  `config/manager/manager.yaml` with kustomize.

## 1. Install Gateway API and an implementation

The controller needs the Gateway API CRDs and a Gateway implementation that
serves `HTTPRoute` (`gateway.networking.k8s.io/v1`). Envoy Gateway, which the
project's CI uses, installs both:

```bash
helm install eg oci://docker.io/envoyproxy/gateway-helm \
  --namespace envoy-gateway-system --create-namespace --wait
```

Any conformant implementation works. Weights and exact header matches are Core
support. Regular-expression header matching, which `match.cookie` and
`splitBy: user` use, is Extended support; check your implementation before relying on it.

## 2. Route production through an HTTPRoute

Each host that split experiments use needs exactly one production `HTTPRoute`
in the experiments' namespace that lists the host in `spec.hostnames`. For
example:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: public
  namespace: production
spec:
  gatewayClassName: eg
  listeners:
  - name: http
    protocol: HTTP
    port: 80
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: api
  namespace: production
spec:
  parentRefs:
  - name: public
  hostnames:
  - api.example.com
  rules:
  - backendRefs:
    - name: checkout     # the production Service
      port: 80
```

The route's Gateway must accept it, and the Gateway must be `Programmed`. An
experiment on a route that no parent Gateway accepts stays `Pending`, with
`TrafficRouted=False` and reason `ParentNotAccepted`. An experiment whose parent
Gateway, or the listener the route names, is not `Programmed` stays `Pending`
with reason `ParentNotProgrammed`. The route keeps its platform rules until both
hold and a pod of the experiment is ready (reason `WorkloadNotReady` until
then). Then the controller applies the split weights, and the experiment's phase
becomes `Running`. Check every production route before you switch:

```bash
kubectl get httproute api -n production \
  -o jsonpath='{range .status.parents[*]}{.parentRef.name}{": "}{.conditions[?(@.type=="Accepted")].status}{"\n"}{end}'
```

At least one parent must show `True`. No output means that no Gateway controller
has picked up the route: check `parentRefs` and the Gateway's class.

The controller never creates or deletes a route. It adds the experiment Service
to this route while an experiment runs, and restores the route when the
experiment stops. If Argo CD or another GitOps tool manages the route with
self-heal, tell it to ignore the route's rules, as
[GitOps](api.md#traffic-backends) shows, or the tool and the controller keep
undoing each other.

## 3. Decide what happens to running split experiments

When the manager starts on the new backend, it removes the routing that the old
one left: under `gateway`, the canary Ingresses of experiments and the splitters
of shared hosts; under `nginx`, the experiment weights and rules on HTTPRoutes. Each running split experiment
then gets its split from the new backend on its next pass, if its host has an
accepted, `Programmed` route. Between the two, the experiment briefly gets no
traffic. One whose host has no such route waits, with the reason in
`TrafficRouted`.

To move experiments over one at a time instead, disable the running split
experiments first and enable each one again after the switch:

```bash
kubectl get experiments -A \
  -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name,TRAFFIC:.spec.traffic,PHASE:.status.phase \
  | awk 'NR==1 || ($3=="split" && $4!="Disabled")'
expo disable <name> -n <namespace>
```

Experiments in `none` mode do not depend on the backend and can keep running.

## 4. Set the backend

With Helm:

```bash
helm upgrade --install expo dist/chart --namespace expo-system \
  --reuse-values --set manager.trafficBackend=gateway
```

With kustomize, set `--traffic-backend=gateway` in the manager's `args` in
`config/manager/manager.yaml` and apply it.

`auto` picks `gateway` when the cluster serves `HTTPRoute` and `nginx`
otherwise, once at startup. An explicit `gateway` on a cluster without the
`HTTPRoute` kind stops the manager at startup, which makes a missing
prerequisite obvious.

The manager logs `Resolved traffic backend` once at startup with the requested
and the resolved value. Installing the Gateway API CRDs later does not change
the backend of a running `auto` manager: restart the manager to pick them up.

Confirm the backend the manager resolved:

```bash
kubectl -n expo-system rollout status deployment/expo-controller-manager
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  | grep 'Resolved traffic backend'
```

## 5. Check with one experiment

Apply a split experiment for the host:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
namespace: production
traffic: split
trafficPercent: 10
host: api.example.com
```

```bash
expo apply -f checkout-v2.yaml
kubectl get experiment experiment-dyn-checkout-v2 -n production \
  -o jsonpath='{.status.conditions[?(@.type=="TrafficRouted")].message}{"\n"}'
kubectl get experiment experiment-dyn-checkout-v2 -n production \
  -o jsonpath='{.status.traffic}{"\n"}'
kubectl get httproute api -n production -o yaml
```

`status.traffic` shows the backend, the route and the parent Gateway that the
controller examined. `TrafficRouted=True` means that parent accepted the route
and is `Programmed` for it. If traffic still does not arrive, inspect the
Gateway's data plane, which the controller does not read:

```json
{"backend":"gateway","route":{"name":"api","parentRef":"production/public"}}
```

The condition reads `Traffic routing configured for mode: split (backend:
gateway)`. The route's rule now sends weight 90 to `checkout` and weight 10 to
`experiment-dyn-checkout-v2-svc`, and its `expo.aleynikov.org/split` annotation
records the original weights. Disable the experiment and the route returns to
its original rules:

```bash
expo disable experiment-dyn-checkout-v2 -n production --force
kubectl get httproute api -n production -o jsonpath='{.spec.rules}{"\n"}'
```

## What happens to the route when an experiment ends

Expo records the original weights of each rule in the route's annotation
`expo.aleynikov.org/split`, with a hash of the rule's matches. When the experiment is
disabled, expires, is deleted or leaves split mode, Expo removes its backends and
rules and puts the recorded weights back. It finds each rule by the hash and never by
its position, so another controller can insert, remove or reorder rules meanwhile.

Someone can also edit a rule while an experiment is on it:

| Edit | What the rule has afterwards | Reported |
|---|---|---|
| Its backends are replaced, without the experiment's | **The edit wins** | If the experiment ends before Expo has seen the edit |
| Only the weights of its backends are changed | **The recorded weights win** | No |
| Its matches are changed | Its original weights, which Expo computes back from the scaled ones | Only if that is not possible |
| A backend is added or removed next to the experiment's | The edit, but the other backends keep the weights that the split had scaled up, such as 90 for 1 | Yes |
| The rule is deleted | It stays deleted | No |
| The annotation `expo.aleynikov.org/split` is deleted | The scaled weights. If all of them are 0, because the experiment had 100%, each backend gets an equal share | Yes |

While an experiment runs, Expo sees an edit within seconds. A rule with replaced
backends then gets the experiment again, on top of the new weights, which are from
then on the ones to restore. So, **to change production weights while an experiment
runs, write the whole list of backends without the experiment's**. Do not change the
weights alone.

If the edited route cannot take the splits of the other experiments on it, for
example because the new weights are above 10,000, all splits come off the route and
the edit stays. Each of the others reports the problem in its own `TrafficRouted`
condition.

### When something was not put back

The experiment has the condition `RestoreSkipped`, with the route, the rule and the
reason, and there is a warning Event with the same text:

```bash
kubectl get experiment experiment-dyn-checkout-v2 -n production \
  -o jsonpath='{.status.conditions[?(@.type=="RestoreSkipped")].message}{"\n"}'
```

```
HTTPRoute api rule 0 keeps the backends and weights that another writer gave it
```

Rules are counted from 0. Compare the rule with what you want production to have. No
condition means that nothing was skipped. The condition stays until the experiment is
started again. A deleted experiment leaves only the Event and a line in the
controller's log.

## If the split is not applied

`TrafficRouted` turns `False`, and its reason and message name the problem:
`NoMatchingRoute` for no route with the host, `ParentNotAccepted` for a route its
Gateway has not accepted, `ParentNotProgrammed` for a route whose Gateway or
listener is not `Programmed`, or `TrafficConfigError` for more than one route or a
Gateway API limit on weights or rules. `CRDsMissing` means the cluster no longer
serves `HTTPRoute`. `kubectl describe experiment` also lists an Event for each
change. [Split not applied on the gateway
backend](troubleshooting.md#split-not-applied-on-the-gateway-backend) lists the
fixes.

## Next

With the gateway backend in place, experiments in several services can share
one membership decision. See
[Share an experiment across services](tag-propagation.md).
