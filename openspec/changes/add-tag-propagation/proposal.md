# Proposal

## Why

`split` mode weights traffic only at the edge Ingress; `docs/api.md` concedes that calls between services are not weighted, so a request can hit the experiment at one service and production at the next. Multi-service experiments (a contract change that spans a boundary) therefore never exercise the combined experiment path, and per-request weighting is not sticky across a trace. Deciding experiment membership once at the edge, carrying it through the call graph, and routing each hop on it fixes both: a dependency's experiment sees exactly the traffic whose parent request was selected, and the split happens once.

## What Changes

1. **Introduce a `tag-propagation` traffic strategy** on the `gateway` backend (it has no ingress-nginx equivalent). The edge decides membership once — by `trafficPercent` weight and/or `match` rules — and stamps a tag; every participating service's route sends tagged requests to its experiment variant and everything else to production.
2. **The edge owns the tag as a trust boundary.** The edge SHALL strip any inbound experiment tag from external clients and set it authoritatively, so clients cannot self-select into a weighted experiment. Internal callers that carry a tag set by the edge are honored.
3. **Carry membership through a pluggable propagation carrier, route on a promoted header.** The tag travels across hops by one of two carriers, chosen by the operator: a W3C `baggage` entry that existing OpenTelemetry context-propagation forwards for free, or a plain header that a service mesh propagates. Either way the data plane routes each hop on a dedicated promoted header, because weight/header routers cannot match reliably on the composite `baggage` header. This is a request-path propagation choice only; it is independent of OpenTelemetry metrics or tracing export, which this change does not require.
4. **Add an `experimentGroup` field to the Experiment** (optional) so the experiments for several services share one membership tag. Experiments in the same group route on the same tag; an experiment with no group keeps today's single-service edge-only behavior.
5. **Define propagation-gap fallback.** If the tag is absent at a hop (an un-instrumented service, or an async boundary such as a queue that drops the carrier), that hop SHALL serve production. Fallback is always to the stable path, so a dropped tag never serves a wrong variant — only a less complete experiment.
6. **Add a propagation-coverage metric as a Prometheus metric** under the `observability` capability: tagged-in requests that actually reached each service's variant, so operators can detect a hop that dropped the tag. Observability stays on Prometheus (per `add-expo-metrics`); the baggage carrier does not pull in an OpenTelemetry metrics pipeline.
7. **Expo generates per-service variant routing, not app propagation.** Expo emits the header-match route rule for each experiment's own service and strips/sets the tag at the edge route it manages; it does not and cannot make application code propagate the carrier — that remains the app/mesh owners' responsibility and is documented as a prerequisite.

This change is **not BREAKING**: it is opt-in via `experimentGroup` on the `gateway` backend; experiments without a group are unchanged.

## Capabilities

### New Capabilities

- `tag-propagation`: A `split`-mode strategy that decides experiment membership once at the edge, carries it across hops through a pluggable carrier (OpenTelemetry baggage or a mesh-propagated header), and routes each service hop on the promoted tag header. Owns the `experimentGroup` field, the edge strip/set trust boundary, per-hop variant routing, and the production fallback when the tag is absent.

### Modified Capabilities

(none — this is an additive, opt-in strategy. It depends on the `gateway` backend from `add-pluggable-traffic-backend` and contributes a metric to the `observability` capability from `add-expo-metrics`, but changes no existing requirement.)

## Impact

- **Depends on**: `add-pluggable-traffic-backend` (the `gateway` backend and its `HTTPRoute` editing). This strategy only applies when that backend is active.
- **Code**: a tag-propagation path in the gateway router (`internal/controller/`), edge-route strip/set of the tag, per-service variant header-match rule generation, `experimentGroup` on `api/v1/experiment_types.go` with webhook/`exp lint` validation, and a Prometheus propagation-coverage metric alongside the `add-expo-metrics` collector.
- **CRD / experiment file**: adds one optional `experimentGroup` field; experiments that omit it are unaffected.
- **Runtime prerequisites (documented, not enforced by Expo)**: a Gateway API data plane (or mesh) that can route on the promoted header, and application services that propagate the chosen carrier (OpenTelemetry baggage, or a header via a mesh). A gap in either degrades to production routing, never to a wrong variant.
- **No OpenTelemetry metrics/tracing dependency**: baggage, when chosen, is used only for request-path context propagation. Observability remains Prometheus (`add-expo-metrics`); this change adds no OTel Collector, metrics SDK, or tracing backend.
- **Security**: the edge strips the inbound experiment tag (baggage entry and promoted header) from external clients; the carrier's scope must avoid leaking the tag to third-party outbound calls.
- **Docs**: `docs/` gains a tag-propagation guide covering the carrier prerequisite (baggage or mesh header), the trust boundary, and the fallback semantics.
