/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License"); you may not use
this file except in compliance with the License. You may obtain a copy of the
License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software distributed
under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
CONDITIONS OF ANY KIND, either express or implied. See the License for the
specific language governing permissions and limitations under the License.
*/

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	// annotationSplit marks a production HTTPRoute that an experiment weights,
	// and records what the experiment changed, so the change can be undone.
	annotationSplit = "expo.aleynikov.org/split"

	// Gateway API limits.
	maxBackendWeight = 1000000
	maxRouteRules    = 16
	maxRuleBackends  = 16
	maxRuleMatches   = 64

	experimentServicePort = 80
)

// splitRecord is the value of annotationSplit.
type splitRecord struct {
	// Experiment names the experiment that weights the route.
	Experiment string `json:"experiment"`
	// Weights holds, per rule index, the rule's backend weights before the
	// experiment changed them. A nil entry is a rule the experiment left alone,
	// and a nil weight is one that was unset.
	Weights [][]*int32 `json:"weights"`
}

// gatewayRouter realizes split mode on the production Gateway API HTTPRoute for
// the experiment's host. Gateway API gives a tie between two routes for the same
// host and path to the older route, so a separate experiment route would get no
// traffic. The router therefore adds the experiment Service to the production
// route's rules, records what it changed in annotationSplit, and undoes exactly
// that on cleanup. It never creates or deletes a route.
type gatewayRouter struct {
	r *ExperimentReconciler
}

func (g *gatewayRouter) Name() string { return TrafficBackendGateway }

// ReconcileSplit weights the one HTTPRoute in the experiment's namespace that
// lists its host. Each pass first undoes the experiment's earlier change and
// then applies the current spec, so a trafficPercent or match change re-weights
// the route, and an unchanged spec writes nothing.
func (g *gatewayRouter) ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	if exp.Spec.Host == nil || *exp.Spec.Host == "" {
		return configErrorf("split mode needs spec.host under the %s backend", TrafficBackendGateway)
	}
	host := *exp.Spec.Host

	routes := &gatewayv1.HTTPRouteList{}
	if err := g.r.List(ctx, routes, client.InNamespace(exp.Namespace)); err != nil {
		return fmt.Errorf("failed to list HTTPRoutes: %w", err)
	}
	var matches []string
	var target *gatewayv1.HTTPRoute
	for i := range routes.Items {
		if routeServesHost(&routes.Items[i], host) {
			target = &routes.Items[i]
			matches = append(matches, target.Name)
		}
	}
	switch len(matches) {
	case 0:
		return configErrorf("no HTTPRoute in namespace %s lists host %s", exp.Namespace, host)
	case 1:
	default:
		slices.Sort(matches)
		return configErrorf("several HTTPRoutes in namespace %s list host %s: %s; split mode needs exactly one",
			exp.Namespace, host, strings.Join(matches, ", "))
	}

	// A route this experiment weighted for an earlier host is restored first.
	for i := range routes.Items {
		route := &routes.Items[i]
		if route.Name != target.Name && weightedBy(route, exp) {
			if err := g.update(ctx, route, func(rt *gatewayv1.HTTPRoute) error {
				stripSplit(rt, exp)
				return nil
			}); err != nil {
				return err
			}
		}
	}

	return g.update(ctx, target, func(rt *gatewayv1.HTTPRoute) error {
		if rec := readSplitRecord(rt); rec != nil && rec.Experiment != exp.Name {
			return configErrorf("HTTPRoute %s is already weighted for experiment %s", rt.Name, rec.Experiment)
		}
		stripSplit(rt, exp)
		return applySplit(rt, exp)
	})
}

// CleanupSplit restores every route in the namespace that the experiment
// weighted. With no such route, or no HTTPRoute kind at all, it does nothing.
func (g *gatewayRouter) CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	routes := &gatewayv1.HTTPRouteList{}
	if err := g.r.List(ctx, routes, client.InNamespace(exp.Namespace)); err != nil {
		if meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("failed to list HTTPRoutes: %w", err)
	}
	for i := range routes.Items {
		if !weightedBy(&routes.Items[i], exp) {
			continue
		}
		if err := g.update(ctx, &routes.Items[i], func(rt *gatewayv1.HTTPRoute) error {
			stripSplit(rt, exp)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// update applies mutate to a copy of route and writes it only when it changed.
// A conflict re-reads the route and applies mutate again, so a concurrent writer
// is never overwritten.
func (g *gatewayRouter) update(ctx context.Context, route *gatewayv1.HTTPRoute, mutate func(*gatewayv1.HTTPRoute) error) error {
	current := route
	first := true
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if !first {
			current = &gatewayv1.HTTPRoute{}
			if err := g.r.reader().Get(ctx, client.ObjectKeyFromObject(route), current); err != nil {
				return err
			}
		}
		first = false
		desired := current.DeepCopy()
		if err := mutate(desired); err != nil {
			return err
		}
		if equality.Semantic.DeepEqual(current, desired) {
			return nil
		}
		if err := g.r.Update(ctx, desired); err != nil {
			return err
		}
		logf.FromContext(ctx).Info("Updated HTTPRoute for split traffic", "httproute", desired.Name)
		return nil
	})
}

// routeServesHost reports whether host is one of the route's hostnames.
func routeServesHost(route *gatewayv1.HTTPRoute, host string) bool {
	return slices.Contains(route.Spec.Hostnames, gatewayv1.Hostname(host))
}

// weightedBy reports whether exp has changed route: the route's record names
// it, or the route still refers to the experiment Service or carries its rules.
func weightedBy(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) bool {
	if rec := readSplitRecord(route); rec != nil && rec.Experiment == exp.Name {
		return true
	}
	prefix := matchRuleNamePrefix(exp)
	for _, rule := range route.Spec.Rules {
		if rule.Name != nil && strings.HasPrefix(string(*rule.Name), prefix) {
			return true
		}
		if experimentRefIndex(rule.BackendRefs, serviceNameFor(exp), route.Namespace) >= 0 {
			return true
		}
	}
	return false
}

// readSplitRecord decodes annotationSplit, or returns nil when it is absent or
// unreadable.
func readSplitRecord(route *gatewayv1.HTTPRoute) *splitRecord {
	raw, ok := route.Annotations[annotationSplit]
	if !ok {
		return nil
	}
	var rec splitRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil
	}
	return &rec
}

// matchRuleNamePrefix is the start of the names of the rules that carry an
// experiment's match block.
func matchRuleNamePrefix(exp *experimentalv1.Experiment) string {
	return "expo-" + exp.Name + "-"
}

// experimentRefIndex returns the index of the backend ref to the experiment
// Service, or -1. Group, kind and namespace may be unset or hold their defaults.
func experimentRefIndex(refs []gatewayv1.HTTPBackendRef, service, namespace string) int {
	for i, ref := range refs {
		r := ref.BackendObjectReference
		if string(r.Name) != service {
			continue
		}
		if r.Group != nil && *r.Group != "" {
			continue
		}
		if r.Kind != nil && *r.Kind != "Service" {
			continue
		}
		if r.Namespace != nil && string(*r.Namespace) != namespace {
			continue
		}
		return i
	}
	return -1
}

// stripSplit undoes exp's change to route: it removes the experiment's match
// rules and backend refs, restores the recorded weights of each rule that still
// refers to the experiment Service, and drops the record. A rule another writer
// rewrote in between keeps what they wrote.
func stripSplit(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) {
	rec := readSplitRecord(route)
	if rec != nil && rec.Experiment != exp.Name {
		rec = nil
	}
	service := serviceNameFor(exp)
	prefix := matchRuleNamePrefix(exp)

	rules := make([]gatewayv1.HTTPRouteRule, 0, len(route.Spec.Rules))
	for i, rule := range route.Spec.Rules {
		if rule.Name != nil && strings.HasPrefix(string(*rule.Name), prefix) {
			continue
		}
		if idx := experimentRefIndex(rule.BackendRefs, service, route.Namespace); idx >= 0 {
			rule.BackendRefs = slices.Delete(slices.Clone(rule.BackendRefs), idx, idx+1)
			if rec != nil && i < len(rec.Weights) && rec.Weights[i] != nil && len(rec.Weights[i]) == len(rule.BackendRefs) {
				for j := range rule.BackendRefs {
					rule.BackendRefs[j].Weight = rec.Weights[i][j]
				}
			}
		}
		rules = append(rules, rule)
	}
	route.Spec.Rules = rules

	if rec != nil || readSplitRecord(route) == nil {
		delete(route.Annotations, annotationSplit)
	}
	if len(route.Annotations) == 0 {
		route.Annotations = nil
	}
}

// applySplit adds exp to a route that holds none of its changes. In each rule
// with production backends of total weight W, every weight w becomes
// w*(100-p) and the experiment Service is added at p*W, so the experiment gets
// p percent of the rule and the production backends keep their ratios. A match
// block adds, per weighted rule, a copy of its matches that also requires the
// header or cookie and routes only to the experiment.
func applySplit(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) error {
	p := experimentalv1.DefaultTrafficPercent
	if exp.Spec.TrafficPercent != nil {
		p = *exp.Spec.TrafficPercent
	}
	service := serviceNameFor(exp)
	extras := matchExtras(exp.Spec.Match)

	rec := splitRecord{Experiment: exp.Name, Weights: make([][]*int32, len(route.Spec.Rules))}
	var matchRules []gatewayv1.HTTPRouteRule
	for i := range route.Spec.Rules {
		rule := &route.Spec.Rules[i]
		var total int64
		for _, ref := range rule.BackendRefs {
			total += int64(weightOf(ref))
		}
		if len(rule.BackendRefs) == 0 || total == 0 {
			continue // A redirect, or a rule that sends nothing to production.
		}
		if total*100 > maxBackendWeight {
			return configErrorf("HTTPRoute %s rule %d: backend weights sum to %d; above %d the split weights "+
				"would pass the Gateway API limit of %d", route.Name, i, total, maxBackendWeight/100, maxBackendWeight)
		}
		if len(rule.BackendRefs) >= maxRuleBackends {
			return configErrorf("HTTPRoute %s rule %d already has %d backends, the Gateway API limit",
				route.Name, i, len(rule.BackendRefs))
		}

		saved := make([]*int32, len(rule.BackendRefs))
		for j, ref := range rule.BackendRefs {
			if ref.Weight != nil {
				saved[j] = new(*ref.Weight)
			}
			rule.BackendRefs[j].Weight = new(weightOf(ref) * (100 - p))
		}
		rec.Weights[i] = saved
		rule.BackendRefs = append(rule.BackendRefs, experimentBackendRef(service, int32(int64(p)*total)))

		if len(extras) > 0 {
			mr, err := matchRule(route.Name, i, rule, extras, matchRuleNamePrefix(exp), service)
			if err != nil {
				return err
			}
			matchRules = append(matchRules, mr)
		}
	}
	if !slices.ContainsFunc(rec.Weights, func(w []*int32) bool { return w != nil }) {
		return configErrorf("HTTPRoute %s has no rule with backends to weight", route.Name)
	}
	if n := len(route.Spec.Rules) + len(matchRules); n > maxRouteRules {
		return configErrorf("HTTPRoute %s would need %d rules for the match block; Gateway API allows %d",
			route.Name, n, maxRouteRules)
	}
	route.Spec.Rules = append(route.Spec.Rules, matchRules...)

	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", annotationSplit, err)
	}
	if route.Annotations == nil {
		route.Annotations = map[string]string{}
	}
	route.Annotations[annotationSplit] = string(data)
	return nil
}

// weightOf returns a backend ref's weight; Gateway API defaults it to 1.
func weightOf(ref gatewayv1.HTTPBackendRef) int32 {
	if ref.Weight == nil {
		return 1
	}
	return *ref.Weight
}

// experimentBackendRef refers to the experiment Service. Group and kind are set
// to their defaults, so the ref reads back from the API server unchanged and an
// unchanged spec writes nothing.
func experimentBackendRef(service string, weight int32) gatewayv1.HTTPBackendRef {
	return gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
		BackendObjectReference: gatewayv1.BackendObjectReference{
			Group: new(gatewayv1.Group("")),
			Kind:  new(gatewayv1.Kind("Service")),
			Name:  gatewayv1.ObjectName(service),
			Port:  new(gatewayv1.PortNumber(experimentServicePort)),
		},
		Weight: new(weight),
	}}
}

// matchExtras returns the header matches that select the experiment, one per
// alternative: the header rule, and the cookie rule as ingress-nginx reads it
// (the cookie set to "always"). A request needs only one of them.
func matchExtras(match *experimentalv1.TrafficMatch) []gatewayv1.HTTPHeaderMatch {
	if match == nil {
		return nil
	}
	var extras []gatewayv1.HTTPHeaderMatch
	if h := match.Header; h != nil {
		extras = append(extras, gatewayv1.HTTPHeaderMatch{
			Type:  new(gatewayv1.HeaderMatchExact),
			Name:  gatewayv1.HTTPHeaderName(h.Name),
			Value: h.Value,
		})
	}
	if match.Cookie != nil {
		extras = append(extras, gatewayv1.HTTPHeaderMatch{
			Type:  new(gatewayv1.HeaderMatchRegularExpression),
			Name:  "Cookie",
			Value: cookieAlwaysPattern(*match.Cookie),
		})
	}
	return extras
}

// cookieAlwaysPattern matches a Cookie header that sets name to "always". Envoy
// matches a header regex against the whole value, so the pattern covers the
// other cookies before and after it.
func cookieAlwaysPattern(name string) string {
	return `(.*;)?\s*` + regexp.QuoteMeta(name) + `=always(;.*)?`
}

// matchRule builds the rule that sends requests matching extras to the
// experiment. Each of the production rule's matches is copied once per extra
// with that header added, so the copy outranks the rule it copies under
// Gateway API precedence; filters and timeouts are copied too.
func matchRule(routeName string, index int, rule *gatewayv1.HTTPRouteRule, extras []gatewayv1.HTTPHeaderMatch,
	namePrefix, service string) (gatewayv1.HTTPRouteRule, error) {
	base := rule.Matches
	if len(base) == 0 {
		base = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/"),
		}}}
	}
	if n := len(base) * len(extras); n > maxRuleMatches {
		return gatewayv1.HTTPRouteRule{}, configErrorf(
			"HTTPRoute %s rule %d would need %d matches for the match block; Gateway API allows %d",
			routeName, index, n, maxRuleMatches)
	}
	var matches []gatewayv1.HTTPRouteMatch
	for _, m := range base {
		for _, extra := range extras {
			c := *m.DeepCopy()
			c.Headers = append(c.Headers, extra)
			matches = append(matches, c)
		}
	}
	copied := rule.DeepCopy()
	return gatewayv1.HTTPRouteRule{
		Name:        new(gatewayv1.SectionName(fmt.Sprintf("%s%d", namePrefix, index))),
		Matches:     matches,
		Filters:     copied.Filters,
		Timeouts:    copied.Timeouts,
		BackendRefs: []gatewayv1.HTTPBackendRef{experimentBackendRef(service, 1)},
	}, nil
}
