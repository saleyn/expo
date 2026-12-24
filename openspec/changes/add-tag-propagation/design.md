# Design

## Context

See proposal.md - Why, and `docs/api.md` on the edge-only limitation of `split`. This builds strictly on `add-pluggable-traffic-backend`: the `gateway` router already finds the production `HTTPRoute` for an experiment's host and reversibly edits its rules (adds the experiment Service as a weighted backend, adds match rules). Tag propagation reuses that editing path but changes *where the dice are rolled* — once at the edge, then by header match at each hop — instead of weighting every edge rule. There is no ingress-nginx equivalent (canary annotations cannot express per-hop membership routing), so this strategy exists only on the `gateway` backend. Expo owns routing objects, not application code, so it cannot make services propagate baggage; it can only generate the routes that act on the tag.

## Goals / Non-Goals

**Goals:**
- Decide membership once; keep a selected request in the experiment across every hop that has a variant.
- Keep the experiment file additive: one optional `experimentGroup`; unset means today's behavior.
- Make every failure mode degrade to production, never to a wrong variant.

**Non-Goals:**
- No ingress-nginx support for this strategy.
- Expo does not instrument applications, run a mesh, or guarantee baggage propagation.
- No change to `trafficPercent`/`match` semantics for ungrouped experiments.
- No new session-affinity primitive beyond the tag itself (a stable tag value is an app/edge choice, out of scope here).

## Decisions

**1. Pluggable carrier; routing always on a promoted header.** The membership tag is propagated hop-to-hop by one of two operator-chosen carriers, and routing always matches a **dedicated header** (e.g. `x-expo-group`), never the carrier directly:
- *OpenTelemetry baggage* (e.g. `baggage: expo.group=checkout-v2`): chosen when services already run OTel context propagation, which forwards the entry across hops with no per-service wiring. This uses only OTel's *propagation* layer — not its metrics SDK, Collector, or tracing export; observability stays on Prometheus (decision 6).
- *Mesh-propagated header*: chosen when a service mesh (Istio/Linkerd) can forward a configured header across hops; no OTel dependency and no app change.

Routing never matches the composite `baggage` header: data planes cannot reliably match a single entry inside it, so the edge/mesh promotes the tag into the dedicated header at each boundary and routes on that. *Alternative rejected:* routing directly on `baggage` via regex header match — Extended/implementation-specific in Gateway API and brittle against entry order and additions. *Alternative rejected:* a plain custom header with no carrier — does not auto-propagate, so every service would need manual forwarding code.

**2. Membership decided at the edge route, carried thereafter.** At the edge `HTTPRoute`, the router keeps the weighted split (reusing the gateway backend's rule editing) but, instead of weighting every downstream, the selected branch sets the promoted header/baggage tag. Every *other* service's route gets a header-match rule: tag present → experiment Service; else fall through to production. So the weight appears once (edge), header matches appear everywhere else. *Alternative rejected:* weight at every hop (today's implicit model) — incoherent traces and compounding probabilities.

**3. `experimentGroup` is the shared tag.** The tag value is the group id, so service A's and service B's experiments in `checkout-v2` match the same header value. An experiment with no group sets no tag and is routed exactly as the base `gateway`/`nginx` split. This keeps membership a cluster-of-experiments concept without a new CRD kind. *Alternative considered:* a separate `ExperimentGroup` CRD — heavier; deferred until grouping needs its own lifecycle.

**4. Edge is a trust boundary.** The edge route strips any inbound `baggage` experiment entry and promoted header from external traffic (a `RequestHeaderModifier`/filter removing them) before the membership filter runs, then sets them authoritatively. Internal east-west traffic that already carries an edge-set tag is trusted. The propagator must be scoped so the tag is not attached to outbound third-party calls. *Why:* otherwise any client self-selects into a weighted experiment, and the weight is meaningless.

**5. Fallback is structural, not detected.** Because each hop routes "tag present → variant, else production", an absent tag *is* the production path; there is nothing to detect or handle. Un-instrumented services and async boundaries therefore degrade safely by construction. The only observability need is measuring how often the tag is present where a variant exists (decision 6).

**6. Propagation-coverage is a Prometheus metric.** Add, under the `observability` capability (which is Prometheus-based, per `add-expo-metrics`), a counter of requests that carried the group tag into each experiment variant versus the variant's total requests, so operators can spot a hop that silently drops the carrier. The controller cannot observe the variant Service's inbound requests, so the counter is emitted data-plane/app-side — a mesh that already exports Prometheus request metrics (Istio) can label by the promoted header, or the app's Prometheus client increments it. The controller's part is exposing the group→service mapping it generated (an `expo_experiment_info` `group` label) so dashboards join on it. Choosing baggage as the carrier does not change this: it introduces no OTel metrics pipeline.

**7. Reversibility inherits from the gateway backend.** The per-hop header-match rules and the edge strip/set filters are added to existing production routes the same reversible, annotated way the gateway backend already edits routes, and `CleanupSplit` removes them. No new ownership model.

### Decision: Tag propagation is opt-in, with an edge role annotation

Enabled by the manager flag `--group-edge-isolation` (default off). The platform
owner writes the edge strip on every rule of the edge route; the controller
verifies it, and moves it while an experiment runs (next decision). The external
route is marked `expo.aleynikov.org/tag-role: edge` by the platform owner, and
the per-hop variant rules go on a separate route marked `tag-role: internal`.
With the flag on, a grouped experiment on a route without the edge annotation
fails with a configuration error. With the flag off, admission rejects
`experimentGroup`. The annotation sits on the Gateway-owned route, not in the
Experiment, so the app team cannot opt its own route into the trust boundary.


### Decision: The strip moves to the production refs while an experiment runs

The first k3d run found that a strip on the rule removes the tag that the
experiment ref sets. Envoy Gateway turns a rule filter into route-level header
changes and a backend ref filter into weighted-cluster changes. By default
Envoy applies the less specific route level last, so the rule's remove wins
over the ref's set, and the selected request leaves the edge untagged. Gateway
API does not fix an order between the two levels.

So, on each rule a grouped experiment weights, the controller takes
`x-expo-group` and `baggage` out of the rule's header filter and puts the same
remove filter on every production ref. The experiment ref sets both headers.
Remove and set then sit at the same level, on different branches, and each
request gets exactly one of them on any implementation. The split record notes
the move, and cleanup puts the strip back on the rule; a route whose strip was
the only header change reads back unchanged. A production ref that already has
its own header filter is a configuration error, because Gateway API allows one
such filter per ref.

*Alternatives rejected:* a strip that runs before routing, such as Envoy
Gateway's `ClientTrafficPolicy` early header removal, works but is
implementation-specific and cannot be checked from the HTTPRoute. Setting
Envoy's `most_specific_header_mutations_wins` is not exposed by Gateway API.
## Risks / Trade-offs

- **Coherence is only as strong as the weakest hop** → fallback is always safe (production), and the coverage metric (decision 6) surfaces gaps; documented as a prerequisite, not a silent guarantee.
- **The carrier crosses trust boundaries** → edge strips the inbound tag (baggage entry and promoted header) and scopes the outbound carrier (decision 4); without this the weighted split is bypassable.
- **Promoting the carrier into the routing header varies by implementation** → scope to meshes/gateways that can promote a baggage entry (or forward a header) into the routing header; document supported setups rather than promising universality.
- **Header/rule growth on shared production routes** → one header-match rule per participating service per group; bounded by experiment count and reversible, same as the gateway backend's existing edits.
- **Depends on an unmerged change** → this change is inert until `add-pluggable-traffic-backend` lands and the `gateway` backend is active; the webhook rejects `experimentGroup` under the `nginx` backend via that change's divergence guard.

## Migration Plan

Additive and opt-in. Ships behind the `gateway` backend; experiments adopt it by setting `experimentGroup` once their services propagate the chosen carrier (baggage or a mesh header). Rollback is removing the field: `CleanupSplit` restores the routes, and ungrouped experiments fall back to plain edge weighting. No data migration.

## Open Questions

- The exact promoted header name and baggage key, which carriers to support first (baggage vs. mesh header), and whether they are operator-configurable — deferrable; it changes a constant and documentation, not the specs, the strategy, or the task breakdown.
- Whether the Prometheus coverage metric is best emitted by a mesh telemetry hook vs. documented as an app responsibility — deferrable; does not change the controller-generated routing.
