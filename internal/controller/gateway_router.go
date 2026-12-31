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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	maxRouteMatches  = 127

	experimentServicePort = 80

	// groupHeader is the promoted routing header that carries an experiment
	// group's membership tag. Routing matches this header, never the baggage
	// entry it is promoted from.
	groupHeader = "x-expo-group"
	// groupBaggage is the baggage header and the key of the group entry in it,
	// the carrier that OpenTelemetry context propagation forwards across hops.
	groupBaggage    = "baggage"
	groupBaggageKey = "expo.group"

	// selectHeader chooses an experiment by name, or production. servedByHeader
	// is on the response to a request that was routed by it.
	selectHeader   = "x-expo-experiment"
	servedByHeader = "x-expo-served-by"
	// productionRules is the owner in the names of the rules for requests that
	// choose production. No object name starts with "-", so it is no
	// experiment's.
	productionRules = "-production"

	// annotationTagRole marks the HTTPRoute that the platform owner exposes
	// outside the cluster. An experimentGroup needs the edge role, set by the
	// platform owner, so that the strip in front of membership is theirs.
	annotationTagRole = "expo.aleynikov.org/tag-role"
	tagRoleEdge       = "edge"
	// tagRoleInternal marks the HTTPRoute that sibling services call. The
	// per-hop variant rules of a grouped experiment go there, never on the edge.
	tagRoleInternal = "internal"
)

// splitRecord is the value of annotationSplit: the weights that the route had
// before any split, and the experiments that split it now.
type splitRecord struct {
	// Experiment names the first experiment in Splits. Earlier releases,
	// which split a route for one experiment only, wrote it without Splits.
	Experiment string `json:"experiment"`
	// Weights holds, per rule index, the rule's backend weights before the
	// split changed them. A nil entry is a rule that was left alone, and a
	// nil weight is one that was unset.
	Weights [][]*int32 `json:"weights"`
	// Keys holds, for each weighted rule, a hash of its matches. Cleanup
	// finds a rule's weights by it, since a rule that someone adds to the
	// route moves the others to new positions. Earlier releases wrote no
	// keys.
	Keys []string `json:"keys,omitempty"`
	// MovedStrip is true when the tag strip of the weighted rules was moved
	// onto their backend refs, so cleanup moves it back.
	MovedStrip bool `json:"movedStrip,omitempty"`
	// Splits holds what each experiment on the route has of it, in order of
	// name. When one changes or leaves, the others are applied again from here.
	Splits []routeSplit `json:"splits,omitempty"`
}

// routeSplit is the part of a route that one experiment has.
type routeSplit struct {
	Experiment string                       `json:"experiment"`
	Percent    int32                        `json:"percent"`
	Match      *experimentalv1.TrafficMatch `json:"match,omitempty"`
	Group      string                       `json:"group,omitempty"`
	// SelectByHeader is true when requests can choose the experiment by name.
	SelectByHeader bool `json:"selectByHeader,omitempty"`
	// ByUser is true when Percent is a share of the users, who are those in
	// Buckets. The experiment then has no weight on the production rules.
	ByUser  bool    `json:"byUser,omitempty"`
	Buckets []int32 `json:"buckets,omitempty"`
}

// weight returns the share of the requests of each production rule that the
// experiment gets.
func (s routeSplit) weight() int32 {
	if s.ByUser {
		return 0
	}
	return s.Percent
}

// routeSplitOf returns the part of a route that exp's spec asks for.
func routeSplitOf(exp *experimentalv1.Experiment) routeSplit {
	s := routeSplit{Experiment: exp.Name, Percent: trafficShare(exp), Match: exp.Spec.Match,
		SelectByHeader: exp.Spec.SelectByHeader, ByUser: experimentalv1.SplitsByUser(&exp.Spec)}
	if s.ByUser {
		s.Buckets = exp.Status.Buckets
	}
	if exp.Spec.ExperimentGroup != nil {
		s.Group = *exp.Spec.ExperimentGroup
	}
	return s
}

// experiment returns a stand-in for the split's experiment, for the functions
// that need only its name.
func (s routeSplit) experiment() *experimentalv1.Experiment {
	return &experimentalv1.Experiment{ObjectMeta: metav1.ObjectMeta{Name: s.Experiment}}
}

// experiments returns the names of the experiments that split the route.
func (rec *splitRecord) experiments() []string {
	if rec == nil {
		return nil
	}
	if len(rec.Splits) == 0 {
		if rec.Experiment == "" {
			return nil
		}
		return []string{rec.Experiment}
	}
	names := make([]string, len(rec.Splits))
	for i, s := range rec.Splits {
		names[i] = s.Experiment
	}
	return names
}

// split returns the part of the experiment called name, or nil.
func (rec *splitRecord) split(name string) *routeSplit {
	if rec == nil {
		return nil
	}
	for i := range rec.Splits {
		if rec.Splits[i].Experiment == name {
			return &rec.Splits[i]
		}
	}
	return nil
}

// heldByEarlierRelease reports whether the record is that of another experiment
// than exp in the format of an earlier release. It does not say what share the
// experiment has, so nothing can be applied next to it until the experiment's
// own pass has written the record again.
func (rec *splitRecord) heldByEarlierRelease(exp *experimentalv1.Experiment) bool {
	return rec != nil && len(rec.Splits) == 0 && rec.Experiment != "" && rec.Experiment != exp.Name
}

// gatewayRouter realizes split mode on the production Gateway API HTTPRoute for
// the experiment's host. Gateway API gives a tie between two routes for the
// same host and path to the older route, so a separate experiment route would
// get no traffic. The router therefore adds the experiment Service to the
// production route's rules, records what it changed in annotationSplit, and
// undoes exactly that on cleanup. Several experiments can split one route; each
// has its own backend, and production keeps the remainder. It never creates or deletes a route.
type gatewayRouter struct {
	r *ExperimentReconciler
}

func (g *gatewayRouter) Name() string { return TrafficBackendGateway }

// ReconcileSplit weights the one HTTPRoute in the experiment's namespace that
// lists its host. Each pass first undoes the experiment's earlier change and
// then applies the current spec, so a trafficPercent or match change re-weights
// the route, and an unchanged spec writes nothing. The weights are written only
// once a parent accepts the route and is Programmed for it, and a pod of the
// experiment is ready. Until then the route keeps its platform rules, and the
// error carries reasonParentNotAccepted, reasonParentNotProgrammed or
// reasonWorkloadNotReady, in that order. The HTTPRoute, Gateway and workload
// watches reconcile the experiment again when any of them changes.
func (g *gatewayRouter) ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	if exp.Spec.Host == nil || *exp.Spec.Host == "" {
		return configErrorf("split mode needs spec.host under the %s backend", TrafficBackendGateway)
	}
	if msg := experimentalv1.SelectionNameReserved(exp); msg != "" {
		return configErrorf("%s", msg)
	}
	host := *exp.Spec.Host
	grouped := exp.Spec.ExperimentGroup != nil && *exp.Spec.ExperimentGroup != ""
	if grouped && !g.r.GroupEdgeIsolation {
		return configErrorf("experimentGroup needs the manager flag --group-edge-isolation")
	}

	routes := &gatewayv1.HTTPRouteList{}
	if err := g.r.List(ctx, routes, client.InNamespace(exp.Namespace)); err != nil {
		return routeListError(err)
	}
	target, err := g.productionRoute(ctx, routes.Items, exp.Namespace, host)
	if err != nil {
		return err
	}
	parent, accepted := examinedParent(target)
	// The weights are written only when a parent accepts the route, that
	// parent is Programmed for it, and the experiment has a ready pod.
	programmed := false
	if accepted {
		if programmed, err = g.parentProgrammed(ctx, target); err != nil {
			return err
		}
	}
	serving := g.r.podsServe(ctx, exp)
	ready := accepted && programmed && serving
	if exp.Status.Traffic == nil {
		exp.Status.Traffic = &experimentalv1.TrafficStatus{Backend: g.Name()}
	}
	exp.Status.Traffic.Route = &experimentalv1.RouteStatus{Name: target.Name, ParentRef: parent}

	// A grouped experiment also needs the internal route that sibling services
	// call. It is checked before anything is written, so a route that cannot
	// take the rules leaves every route unchanged.
	var internal *gatewayv1.HTTPRoute
	if grouped {
		var err error
		if internal, err = internalRouteFor(routes.Items, host); err != nil {
			return err
		}
		probe := internal.DeepCopy()
		stripTagRules(probe, exp)
		if err := applyTagRules(probe, exp); err != nil {
			return err
		}
	}

	// Routes that this experiment changed for an earlier host are restored first.
	if err := g.restoreEarlierRoutes(ctx, routes.Items, exp, target.Name, internal); err != nil {
		return err
	}

	members, err := g.r.hostMembers(ctx, exp)
	if err != nil {
		return err
	}
	members = clusterMembers(members)
	reserved, err := g.checkSplitBy(ctx, exp, members)
	if err != nil {
		return err
	}
	byUser := experimentalv1.SplitsByUser(&exp.Spec)
	owned := exp.Status.Buckets
	var lost []string
	if err := g.update(ctx, target, func(rt *gatewayv1.HTTPRoute) error {
		if err := checkSplitTarget(rt, exp); err != nil {
			return err
		}
		owned = ownedBuckets(rt, exp.Name, owned)
		// The others keep the share they have. One that is stopped or gone
		// may still be on the route until its own pass. The budget no longer
		// counts it, so it goes now.
		splits, restored := removeSplits(rt, exp)
		// A rewritten rule is not reported here: its new weights become the
		// recorded ones below, so nothing is lost.
		lost = restored.lost
		splits = slices.DeleteFunc(splits, func(s routeSplit) bool {
			return !slices.ContainsFunc(members, func(m *experimentalv1.Experiment) bool {
				return m.Name == s.Experiment && holdsShare(m)
			})
		})
		// The splits are off the route, and the rule-level strip that they
		// moved onto the backend refs is back, so the check sees the
		// platform's route.
		if grouped {
			if err := checkEdgeRoute(rt); err != nil {
				return err
			}
		}
		// The split of exp is not applied until it can carry traffic. A
		// watch reconciles the experiment when that changes.
		if ready {
			if byUser {
				if err := takeBuckets(exp, owned, splits, reserved); err != nil {
					return err
				}
			}
			splits = append(splits, routeSplitOf(exp))
		}
		return applySplits(rt, splits)
	}); err != nil {
		return err
	}
	g.r.reportRestoreSkipped(ctx, exp, lost)
	if err := g.updateInternalRoute(ctx, internal, exp, ready); err != nil {
		return err
	}

	return splitWaitError(exp, target.Name, parent, accepted, programmed, serving)
}

// updateInternalRoute writes the tag rules of a grouped experiment to its
// internal route, or removes them while the experiment is not ready. An
// experiment without a group has no internal route.
func (g *gatewayRouter) updateInternalRoute(ctx context.Context, internal *gatewayv1.HTTPRoute,
	exp *experimentalv1.Experiment, ready bool) error {
	if internal == nil {
		return nil
	}
	return g.update(ctx, internal, func(rt *gatewayv1.HTTPRoute) error {
		stripTagRules(rt, exp)
		if !ready {
			return nil
		}
		return applyTagRules(rt, exp)
	})
}

// checkSplitBy refuses exp when another experiment among members divides the
// host in the other way. For an experiment that is split by user it returns the
// buckets that others on the host have reserved.
func (g *gatewayRouter) checkSplitBy(ctx context.Context, exp *experimentalv1.Experiment,
	members []*experimentalv1.Experiment) ([]int32, error) {
	byUser := experimentalv1.SplitsByUser(&exp.Spec)
	if other := splitByConflict(members, exp); other != nil {
		return nil, configErrorWithReason(reasonSplitByConflict, "experiment %s divides host %s by %s, so this "+
			"one cannot divide it by %s; use the same splitBy, or trafficPercent: 0",
			other.Name, *exp.Spec.Host, splitByOf(routedByUser(other)), splitByOf(byUser))
	}
	if !byUser {
		return nil, nil
	}
	return g.r.reservedBuckets(ctx, exp)
}

// checkSplitTarget refuses a production route that cannot take the split of exp.
func checkSplitTarget(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) error {
	if rec := readSplitRecord(route); rec.heldByEarlierRelease(exp) {
		return configErrorf("HTTPRoute %s is already weighted for experiment %s, in the format of an "+
			"earlier release; it can be shared once that experiment is reconciled", route.Name, rec.Experiment)
	}
	if experimentalv1.SplitsByUser(&exp.Spec) && !edgeSetsBuckets(route) {
		return configErrorf("HTTPRoute %s needs the annotation %s: \"true\" for splitBy: user, which says "+
			"that the edge sets the %s header", route.Name, annotationEdgeBuckets, bucketHeader)
	}
	return nil
}

// ownedBuckets returns the buckets that the experiment name has on route, or
// status when it has none there. The record on the route is what users get now,
// so it comes before the status, which a failed write can leave behind.
func ownedBuckets(route *gatewayv1.HTTPRoute, name string, status []int32) []int32 {
	if s := readSplitRecord(route).split(name); s != nil && len(s.Buckets) > 0 {
		return s.Buckets
	}
	return status
}

// takeBuckets records in the status of exp the buckets that it gets on a route
// that holds splits. Every percent is one bucket.
func takeBuckets(exp *experimentalv1.Experiment, owned []int32, splits []routeSplit, reserved []int32) error {
	var routed []int32
	for _, s := range splits {
		routed = append(routed, s.Buckets...)
	}
	want := trafficShare(exp)
	picked := pickBuckets(exp.Name, want, owned, routed, reserved)
	if len(picked) < int(want) {
		return configErrorf("only %d of the %d user buckets that this experiment needs are free on host %s; "+
			"other experiments with splitBy: user own the rest", len(picked), want, *exp.Spec.Host)
	}
	exp.Status.Buckets = picked
	return nil
}

// splitWaitError returns the error of a split that is not written yet, or nil
// when it is: the route's parent is checked first, then the experiment's pods.
func splitWaitError(exp *experimentalv1.Experiment, route, parent string,
	accepted, programmed, serving bool) error {
	switch {
	case !accepted:
		return parentNotAccepted(route, parent)
	case !programmed:
		return parentNotProgrammed(route, parent)
	case !serving:
		return workloadNotReady(exp)
	}
	return nil
}

// restoreEarlierRoutes undoes the changes that exp made to routes other than
// target, the route for its current host. The internal route is skipped when
// it is the one that the current host needs, since the caller writes it.
func (g *gatewayRouter) restoreEarlierRoutes(ctx context.Context,
	routes []gatewayv1.HTTPRoute, exp *experimentalv1.Experiment, target string,
	internal *gatewayv1.HTTPRoute) error {
	for i := range routes {
		route := &routes[i]
		if route.Name == target {
			continue
		}
		if weightedBy(route, exp) {
			if err := g.restoreRoute(ctx, route, exp); err != nil {
				return err
			}
		}
		if routeRole(route) == tagRoleInternal && (internal == nil || internal.Name != route.Name) &&
			hasTagRules(route, exp) {
			if err := g.update(ctx, route, func(rt *gatewayv1.HTTPRoute) error {
				stripTagRules(rt, exp)
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// productionRoute returns the one route that lists host, not counting internal
// routes. No such route, or several, is a configuration error.
func (g *gatewayRouter) productionRoute(ctx context.Context, routes []gatewayv1.HTTPRoute,
	namespace, host string) (*gatewayv1.HTTPRoute, error) {
	var matches []string
	var target *gatewayv1.HTTPRoute
	for i := range routes {
		if routeServesHost(&routes[i], host) && routeRole(&routes[i]) != tagRoleInternal {
			target = &routes[i]
			matches = append(matches, target.Name)
		}
	}
	switch len(matches) {
	case 0:
		// Removing the CRD deletes its routes, which empties the manager's
		// cache without failing the cached List. A live read tells a missing
		// kind from a host without a route.
		if err := g.r.reader().List(ctx, &gatewayv1.HTTPRouteList{},
			client.InNamespace(namespace), client.Limit(1)); err != nil {
			return nil, routeListError(err)
		}
		return nil, configErrorWithReason(reasonNoMatchingRoute, "no HTTPRoute in namespace %s lists host %s", namespace, host)
	case 1:
		return target, nil
	default:
		slices.Sort(matches)
		return nil, configErrorf("several HTTPRoutes in namespace %s list host %s: %s; split mode needs exactly one",
			namespace, host, strings.Join(matches, ", "))
	}
}

// parentNotAccepted returns the error for a route that no parent accepts. An
// empty parent means the route names none.
func parentNotAccepted(route, parent string) error {
	if parent == "" {
		return configErrorWithReason(reasonParentNotAccepted,
			"HTTPRoute %s names no parent Gateway in parentRefs", route)
	}
	return configErrorWithReason(reasonParentNotAccepted,
		"HTTPRoute %s is not accepted by its parent Gateway %s", route, parent)
}

// parentNotProgrammed returns the error for a route that a parent accepts while
// that parent, or the listener the route names, is not Programmed.
func parentNotProgrammed(route, parent string) error {
	return configErrorWithReason(reasonParentNotProgrammed,
		"HTTPRoute %s is accepted by its parent Gateway %s, which is not Programmed for it",
		route, parent)
}

// acceptedParentRef returns the parentRef of the first parent that accepts
// route, or nil when none does. It matches examinedParent's choice.
func acceptedParentRef(route *gatewayv1.HTTPRoute) *gatewayv1.ParentReference {
	for i := range route.Status.Parents {
		p := &route.Status.Parents[i]
		if meta.IsStatusConditionTrue(p.Conditions, string(gatewayv1.RouteConditionAccepted)) {
			return &p.ParentRef
		}
	}
	return nil
}

// parentProgrammed reports whether the accepting parent Gateway of route is
// Programmed, and, when the parentRef names a listener with its sectionName,
// whether that listener is Programmed too. A Gateway that does not exist is not
// Programmed, and neither is a listener missing from the Gateway status.
func (g *gatewayRouter) parentProgrammed(ctx context.Context, route *gatewayv1.HTTPRoute) (bool, error) {
	ref := acceptedParentRef(route)
	if ref == nil {
		return false, nil
	}
	namespace := route.Namespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	gw := &gatewayv1.Gateway{}
	err := g.r.reader().Get(ctx, client.ObjectKey{Namespace: namespace, Name: string(ref.Name)}, gw)
	// A Gateway that does not exist, or a cluster that does not serve the
	// kind, cannot program a route, so the route is not Programmed.
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to get parent Gateway %s/%s: %w", namespace, ref.Name, err)
	}
	// A Gateway that is not Programmed serves no listener, so its own status
	// is checked first, whether or not the parentRef names a listener.
	if !meta.IsStatusConditionTrue(gw.Status.Conditions,
		string(gatewayv1.GatewayConditionProgrammed)) {
		return false, nil
	}
	if ref.SectionName == nil {
		return true, nil
	}
	for _, l := range gw.Status.Listeners {
		if l.Name == *ref.SectionName {
			return meta.IsStatusConditionTrue(l.Conditions,
				string(gatewayv1.ListenerConditionProgrammed)), nil
		}
	}
	return false, nil
}

// routeListError wraps a failed List of HTTPRoutes. It is a configuration error
// with reasonCRDsMissing when the cluster does not serve the kind: the client
// finds no mapping for it, or the API server answers 404, which a List in a
// namespace gives for no other cause.
func routeListError(err error) error {
	if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
		return configErrorWithReason(reasonCRDsMissing,
			"the cluster does not serve the HTTPRoute kind of %s: %v",
			gatewayv1.GroupVersion, err)
	}
	return fmt.Errorf("failed to list HTTPRoutes: %w", err)
}

// examinedParent returns the parent Gateway that decides whether route carries
// traffic, as namespace/name, and whether it accepts the route. That is the
// first parent whose Accepted condition is True in the route's status, which
// the Gateway controller writes. With none, it is the first of the route's
// parentRefs, or "" when the route names no parent.
func examinedParent(route *gatewayv1.HTTPRoute) (string, bool) {
	for _, p := range route.Status.Parents {
		if meta.IsStatusConditionTrue(p.Conditions, string(gatewayv1.RouteConditionAccepted)) {
			return parentName(p.ParentRef, route.Namespace), true
		}
	}
	if len(route.Spec.ParentRefs) == 0 {
		return "", false
	}
	return parentName(route.Spec.ParentRefs[0], route.Namespace), false
}

// parentName returns ref as namespace/name. A ref without a namespace names a
// parent in the route's namespace.
func parentName(ref gatewayv1.ParentReference, routeNamespace string) string {
	namespace := routeNamespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	return namespace + "/" + string(ref.Name)
}

// CleanupSplit restores every route in the namespace that the experiment
// weighted, and removes the tag rules it added to internal routes. With no such
// route, or no HTTPRoute kind at all, it does nothing.
func (g *gatewayRouter) CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	routes := &gatewayv1.HTTPRouteList{}
	if err := g.r.List(ctx, routes, client.InNamespace(exp.Namespace)); err != nil {
		if meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("failed to list HTTPRoutes: %w", err)
	}
	return g.cleanupRoutes(ctx, routes.Items, exp)
}

// restoreRoute writes route without the split of exp, and reports what it could
// not put back.
func (g *gatewayRouter) restoreRoute(ctx context.Context, route *gatewayv1.HTTPRoute,
	exp *experimentalv1.Experiment) error {
	var skipped []string
	if err := g.update(ctx, route, func(rt *gatewayv1.HTTPRoute) error {
		skipped = stripSplit(rt, exp)
		return nil
	}); err != nil {
		return err
	}
	g.r.reportRestoreSkipped(ctx, exp, skipped)
	return nil
}

// cleanupRoutes restores each of routes that exp weighted and removes the tag
// rules exp added to internal routes. Other routes are left alone.
func (g *gatewayRouter) cleanupRoutes(ctx context.Context, routes []gatewayv1.HTTPRoute,
	exp *experimentalv1.Experiment) error {
	for i := range routes {
		route := &routes[i]
		switch {
		case weightedBy(route, exp):
			if err := g.restoreRoute(ctx, route, exp); err != nil {
				return err
			}
		case routeRole(route) == tagRoleInternal && hasTagRules(route, exp):
			if err := g.update(ctx, route, func(rt *gatewayv1.HTTPRoute) error {
				stripTagRules(rt, exp)
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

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
	if routeRole(route) == tagRoleInternal {
		return false // An internal route carries tag rules, not weights.
	}
	if slices.Contains(readSplitRecord(route).experiments(), exp.Name) {
		return true
	}
	for _, rule := range route.Spec.Rules {
		if ownsRule(rule, exp) {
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

// stripSplit undoes exp's change to route and leaves the splits of the other
// experiments on it, whose production backends then share what exp had. It
// returns a message for each part of the route that is not as it was before the
// splits, because another writer changed the route.
func stripSplit(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) []string {
	splits, restored := removeSplits(route, exp)
	skipped := slices.Concat(restored.lost, restored.rewritten)
	if err := applySplits(route, splits); err != nil {
		// Someone changed the route so that it cannot take the others any
		// more. It is the platform's route now, and their own passes, which
		// the change to the route starts, report the error to them.
		names := make([]string, len(splits))
		for i, s := range splits {
			names[i] = s.Experiment
		}
		skipped = append(skipped, fmt.Sprintf("HTTPRoute %s can no longer take the splits of %s, so they "+
			"are off it too: %v", route.Name, strings.Join(names, ", "), err))
	}
	return skipped
}

// restoreReport says which rules of a route did not get their recorded weights
// back, one message per rule.
type restoreReport struct {
	// lost are the rules whose original weights nothing tells any more.
	lost []string
	// rewritten are the rules that another writer took the experiments off
	// and gave other weights. They keep them.
	rewritten []string
}

// removeSplits undoes every split of route and returns those of the experiments
// other than exp. It removes their match rules and backend refs, and what exp
// has on the route even if the record does not name it, restores the recorded
// weights of each rule that still refers to an experiment Service, wherever it
// is in the route now, moves the tag strip back from the refs to the rule, and
// drops the record. A rule another writer rewrote in between keeps what they
// wrote, which the report says. A record of another experiment in the format of an earlier release is
// left alone, with what that experiment has on the route. A split by user is not
// returned when the platform owner has withdrawn annotationEdgeBuckets.
func removeSplits(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) ([]routeSplit, restoreReport) {
	var report restoreReport
	rec := readSplitRecord(route)
	foreign := rec.heldByEarlierRelease(exp)
	if foreign {
		rec = nil
	}
	onRoute := []*experimentalv1.Experiment{exp}
	var others []routeSplit
	if rec != nil {
		for _, s := range rec.Splits {
			if s.Experiment != exp.Name {
				if !s.ByUser || edgeSetsBuckets(route) {
					others = append(others, s)
				}
				onRoute = append(onRoute, s.experiment())
			}
		}
	}
	services := make([]string, len(onRoute))
	for i, e := range onRoute {
		services[i] = serviceNameFor(e)
	}

	restorer := newWeightRestorer(rec, route, services)
	rules := make([]gatewayv1.HTTPRouteRule, 0, len(route.Spec.Rules))
	for i := range route.Spec.Rules {
		rule := *route.Spec.Rules[i].DeepCopy()
		if slices.ContainsFunc(onRoute, func(e *experimentalv1.Experiment) bool { return ownsRule(rule, e) }) ||
			(!foreign && ruleExperiment(rule) == productionRules) {
			continue
		}
		if rec != nil && rec.MovedStrip {
			restoreRuleStrip(&rule)
		}
		if refs, share, found := productionRefs(rule.BackendRefs, services, route.Namespace); found {
			rule.BackendRefs = refs
			if !restorer.restore(i, &rule, share) {
				report.lost = append(report.lost, fmt.Sprintf("HTTPRoute %s rule %d did not get its original weights "+
					"back, because they cannot be told any more; check its weights", route.Name, len(rules)))
			}
		} else if restorer.rewritten(&rule) {
			report.rewritten = append(report.rewritten, fmt.Sprintf("HTTPRoute %s rule %d keeps the backends and "+
				"weights that another writer gave it", route.Name, len(rules)))
		}
		rules = append(rules, rule)
	}
	route.Spec.Rules = rules

	if !foreign {
		delete(route.Annotations, annotationSplit)
	}
	if len(route.Annotations) == 0 {
		route.Annotations = nil
	}
	return others, report
}

// productionRefs returns refs without those to the experiment services, and the
// sum of the weights those had. found is false when there are none.
func productionRefs(refs []gatewayv1.HTTPBackendRef, services []string,
	namespace string) (production []gatewayv1.HTTPBackendRef, share int32, found bool) {
	production = slices.Clone(refs)
	for _, service := range services {
		if idx := experimentRefIndex(production, service, namespace); idx >= 0 {
			share += weightOf(production[idx])
			production = slices.Delete(production, idx, idx+1)
			found = true
		}
	}
	return production, share, found
}

// ruleKey identifies a rule by a hash of its matches, which weighting a rule
// does not change.
func ruleKey(rule *gatewayv1.HTTPRouteRule) string {
	data, err := json.Marshal(rule.Matches)
	if err != nil {
		return "" // Matches hold only strings and numbers, so this is unreachable.
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:4])
}

// weightRestorer gives the rules of a weighted route the weights they had
// before the split. rec is nil when the route has no record of it.
type weightRestorer struct {
	rec *splitRecord
	// entry maps a rule's position in the route to its entry in rec, for
	// the rules that a key identifies. taken marks the entries in it.
	entry map[int]int
	taken map[int]bool
}

// newWeightRestorer matches the rules of route that refer to services with the
// entries of rec by their keys. Rules can share a key. Each then takes the
// first free entry whose weights are those that its scaled weights came from,
// and the first free one of all when none are, since rules mostly keep their
// order.
func newWeightRestorer(rec *splitRecord, route *gatewayv1.HTTPRoute, services []string) *weightRestorer {
	w := &weightRestorer{rec: rec, entry: map[int]int{}, taken: map[int]bool{}}
	if rec == nil || len(rec.Keys) != len(rec.Weights) {
		return w
	}
	for _, confirm := range []bool{true, false} {
		for i := range route.Spec.Rules {
			rule := &route.Spec.Rules[i]
			refs, share, found := productionRefs(rule.BackendRefs, services, route.Namespace)
			if _, ok := w.entry[i]; ok || !found {
				continue
			}
			unscaled := unscaledWeights(refs, share)
			key := ruleKey(rule)
			for k, saved := range rec.Weights {
				if w.taken[k] || saved == nil || rec.Keys[k] != key || (confirm && !sameWeights(saved, unscaled)) {
					continue
				}
				w.entry[i], w.taken[k] = k, true
				break
			}
		}
	}
	return w
}

// restore puts back the weights of rule, which is at position i of the route
// and holds only its production refs. share is the weight that the experiment
// refs had together.
//
// A rule that a key identifies takes its recorded weights. For any other, the
// weights in the route tell what they were, because the split only scaled them;
// see unscaledWeights. The entry at the rule's position is used when they do
// not, as they cannot at 100 percent, where every production weight is 0. It
// returns false when nothing tells the original weights.
func (w *weightRestorer) restore(i int, rule *gatewayv1.HTTPRouteRule, share int32) bool {
	if len(rule.BackendRefs) == 0 {
		return true // Another writer left no production backend to weight.
	}
	saved := w.originals(i, rule, share)
	restored := saved != nil
	if saved == nil && !slices.ContainsFunc(rule.BackendRefs, func(ref gatewayv1.HTTPBackendRef) bool {
		return weightOf(ref) != 0
	}) {
		// Nothing tells the weights, and all zero would fail every
		// request of the rule, so the backends share it equally.
		saved = make([]*int32, len(rule.BackendRefs))
	}
	for j := range saved {
		rule.BackendRefs[j].Weight = saved[j]
	}
	return restored
}

// originals returns the weights that rule had before the split, or nil when
// nothing tells them. See restore for the arguments.
func (w *weightRestorer) originals(i int, rule *gatewayv1.HTTPRouteRule, share int32) []*int32 {
	if w.rec == nil {
		return nil
	}
	k, known := w.entry[i]
	if !known {
		k = i
	}
	var saved []*int32
	if k < len(w.rec.Weights) && (known || !w.taken[k]) && len(w.rec.Weights[k]) == len(rule.BackendRefs) {
		saved = w.rec.Weights[k]
	}
	if !known {
		if unscaled := unscaledWeights(rule.BackendRefs, share); unscaled != nil && !sameWeights(saved, unscaled) {
			saved = unscaled
		}
	}
	return saved
}

// rewritten reports whether rule, which has no experiment backend, is one that
// the split weighted and now has weights other than the recorded ones. A rule
// that has them, as after a GitOps tool reverted the route, needs no restore.
func (w *weightRestorer) rewritten(rule *gatewayv1.HTTPRouteRule) bool {
	if w.rec == nil || len(w.rec.Keys) != len(w.rec.Weights) {
		return false
	}
	weights := make([]*int32, len(rule.BackendRefs))
	for j, ref := range rule.BackendRefs {
		weights[j] = ref.Weight
	}
	key, entry := ruleKey(rule), -1
	for k, saved := range w.rec.Weights {
		if w.taken[k] || saved == nil || w.rec.Keys[k] != key {
			continue
		}
		if sameWeights(saved, weights) {
			w.taken[k] = true
			return false
		}
		if entry < 0 {
			entry = k
		}
	}
	if entry < 0 {
		return false
	}
	w.taken[entry] = true
	return true
}

// unscaledWeights undoes the scaling of applySplits from the route alone, or
// returns nil when refs and share do not have its form. applySplits turns
// weights w of total W into w*(100-p) and gives the experiments p*W together,
// so all of them add up to 100*W.
func unscaledWeights(refs []gatewayv1.HTTPBackendRef, share int32) []*int32 {
	sum := int64(share)
	for _, ref := range refs {
		sum += int64(weightOf(ref))
	}
	total := sum / 100
	if total == 0 || sum%100 != 0 || int64(share)%total != 0 {
		return nil
	}
	rest := 100 - int64(share)/total
	if rest <= 0 {
		return nil
	}
	weights := make([]*int32, len(refs))
	for j, ref := range refs {
		scaled := int64(weightOf(ref))
		if scaled%rest != 0 {
			return nil
		}
		weights[j] = new(int32(scaled / rest))
	}
	return weights
}

// sameWeights reports whether saved holds the weights in want, counting an
// unset weight as the default of 1.
func sameWeights(saved, want []*int32) bool {
	return slices.EqualFunc(saved, want, func(a, b *int32) bool {
		return weightOr1(a) == weightOr1(b)
	})
}

// applySplit adds exp to route, next to the experiments that split it already.
func applySplit(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) error {
	desired := route.DeepCopy()
	splits, _ := removeSplits(desired, exp)
	if err := applySplits(desired, append(splits, routeSplitOf(exp))); err != nil {
		return err
	}
	*route = *desired
	return nil
}

// applySplits applies splits to a route that holds none. In each rule with
// production backends of total weight W, every weight w becomes w*(100-S),
// where S is the sum of the percentages, and each experiment Service is added at
// p*W for its own percentage p. So each experiment gets p percent of the rule
// and the production backends keep their ratios. The splits are applied in order
// of name, so the result does not depend on which experiment is reconciled.
//
// A match block, and selectByHeader, add copies of the matches of each weighted
// rule that also require a header or cookie and route only to the experiment. A
// copy has one more header than its original, so it wins over it. Two copies of
// one rule tie, and then the first in the route wins. So the rules for names come
// first, then those for match, then those for the buckets of an experiment that
// is split by user, which has no weight. They all follow the platform's rules,
// which keeps a redirect ahead of a copy that ties with it. While requests can
// choose an experiment by name, they can choose production too, which gets a copy
// of each rule with the original weights.
//
// For a grouped experiment the tag strip of each weighted rule moves to its
// production refs, and the experiment ref sets the tag; see moveStripToRefs. An
// experiment without a group on such a route strips the tag on its ref, as
// production does.
//
// On an error the route is unchanged.
func applySplits(route *gatewayv1.HTTPRoute, splits []routeSplit) error {
	if len(splits) == 0 {
		return nil
	}
	splits = slices.Clone(splits)
	slices.SortFunc(splits, func(a, b routeSplit) int { return strings.Compare(a.Experiment, b.Experiment) })
	asked, percent, weighted := sumSplits(splits)
	if asked > 100 {
		return configErrorf("HTTPRoute %s: the experiments ask for %d%% of its traffic", route.Name, asked)
	}
	grouped := slices.ContainsFunc(splits, func(s routeSplit) bool { return s.Group != "" })
	moved := slices.ContainsFunc(splits, func(s routeSplit) bool { return s.Group != "" && !s.ByUser })

	rules := make([]gatewayv1.HTTPRouteRule, len(route.Spec.Rules))
	for i := range route.Spec.Rules {
		rules[i] = *route.Spec.Rules[i].DeepCopy()
	}
	rec := splitRecord{
		Experiment: splits[0].Experiment,
		Weights:    make([][]*int32, len(rules)),
		Keys:       make([]string, len(rules)),
		MovedStrip: moved,
		Splits:     splits,
	}
	added := newExperimentRules(splits)
	routable := false
	for i := range rules {
		rule := &rules[i]
		original := &route.Spec.Rules[i]
		var total int64
		for _, ref := range rule.BackendRefs {
			total += int64(weightOf(ref))
		}
		if len(rule.BackendRefs) == 0 || total == 0 {
			continue // A redirect, or a rule that sends nothing to production.
		}
		routable = true
		if weighted > 0 && total*100 > maxBackendWeight {
			return configErrorf("HTTPRoute %s rule %d: backend weights sum to %d; above %d the split weights "+
				"would pass the Gateway API limit of %d", route.Name, i, total, maxBackendWeight/100, maxBackendWeight)
		}
		if n := len(rule.BackendRefs); n+weighted > maxRuleBackends {
			return configErrorf("HTTPRoute %s rule %d already has %d backends; with %d for experiments it would "+
				"pass the Gateway API limit of %d", route.Name, i, n, weighted, maxRuleBackends)
		}

		// The rule that a grouped experiment's own rules copy: without the
		// strip, since their backend ref sets the tag.
		var unstripped *gatewayv1.HTTPRouteRule
		if grouped {
			unstripped = original.DeepCopy()
			if err := moveStripToRefs(route.Name, i, unstripped); err != nil {
				return err
			}
		}
		if weighted > 0 {
			saved := make([]*int32, len(rule.BackendRefs))
			for j, ref := range rule.BackendRefs {
				if ref.Weight != nil {
					saved[j] = new(*ref.Weight)
				}
				rule.BackendRefs[j].Weight = new(weightOf(ref) * (100 - percent))
			}
			rec.Weights[i] = saved
			rec.Keys[i] = ruleKey(rule)
			if moved {
				if err := moveStripToRefs(route.Name, i, rule); err != nil {
					return err
				}
			}
		}
		for _, s := range splits {
			if s.ByUser {
				continue
			}
			ref := experimentBackendRef(serviceNameFor(s.experiment()), int32(int64(s.Percent)*total), &s.Group)
			if s.Group == "" && moved {
				ref.Filters = append(ref.Filters, refStripFilter())
			}
			rule.BackendRefs = append(rule.BackendRefs, ref)
		}
		if err := added.addCopies(route.Name, i, original, unstripped); err != nil {
			return err
		}
	}
	if !routable {
		return configErrorf("HTTPRoute %s has no rule with backends to weight", route.Name)
	}
	rules = slices.Concat(rules, added.named())
	if err := checkRouteLimits(route.Name, rules); err != nil {
		return err
	}

	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", annotationSplit, err)
	}
	route.Spec.Rules = rules
	if route.Annotations == nil {
		route.Annotations = map[string]string{}
	}
	route.Annotations[annotationSplit] = string(data)
	return nil
}

// sumSplits returns the percentages that splits ask for together, the part of
// them that the weights give to experiments, and how many experiments have a
// weight.
func sumSplits(splits []routeSplit) (asked, percent int32, weighted int) {
	for _, s := range splits {
		asked += s.Percent
		percent += s.weight()
		if !s.ByUser {
			weighted++
		}
	}
	return asked, percent, weighted
}

// checkRouteLimits refuses rules that the Gateway API does not accept on the
// HTTPRoute name because there are too many of them, or of their matches.
func checkRouteLimits(name string, rules []gatewayv1.HTTPRouteRule) error {
	if n := len(rules); n > maxRouteRules {
		return configErrorf("HTTPRoute %s would need %d rules with those of its experiments; Gateway API allows %d",
			name, n, maxRouteRules)
	}
	matches := 0
	for i := range rules {
		matches += max(1, len(rules[i].Matches)) // The API server fills in one.
	}
	if matches > maxRouteMatches {
		return configErrorf("HTTPRoute %s would need %d matches with those of its experiments; Gateway API allows %d",
			name, matches, maxRouteMatches)
	}
	return nil
}

// experimentRules are the rules that splits add to a route. names, matches and
// buckets have one element per split.
type experimentRules struct {
	splits                  []routeSplit
	names, matches, buckets []addedRules
	production              addedRules
	selectable              bool // Requests can choose an experiment by name.
}

func newExperimentRules(splits []routeSplit) *experimentRules {
	n := len(splits)
	a := &experimentRules{
		splits:     splits,
		names:      make([]addedRules, n),
		matches:    make([]addedRules, n),
		buckets:    make([]addedRules, n),
		production: addedRules{owner: productionRules},
	}
	for k, s := range splits {
		a.names[k].owner, a.matches[k].owner, a.buckets[k].owner = s.Experiment, s.Experiment, s.Experiment
		a.selectable = a.selectable || s.SelectByHeader
	}
	return a
}

// addCopies adds the copies of rule i of the HTTPRoute routeName. original is the
// platform's rule, and unstripped is what grouped experiments copy instead.
func (a *experimentRules) addCopies(routeName string, i int, original, unstripped *gatewayv1.HTTPRouteRule) error {
	for k, s := range a.splits {
		source := original
		if s.Group != "" {
			source = unstripped
		}
		service, prefix := serviceNameFor(s.experiment()), matchRuleNamePrefix(s.experiment())
		if s.SelectByHeader {
			nr, err := matchRule(routeName, i, source, nameExtras(experimentalv1.SelectionNames(s.Experiment)...),
				prefix, service, &s.Group)
			if err != nil {
				return err
			}
			nr.Filters = setResponseHeader(nr.Filters, servedByHeader, s.Experiment)
			a.names[k].add(nr)
		}
		if extras := matchExtras(s.Match); len(extras) > 0 {
			mr, err := matchRule(routeName, i, source, extras, prefix, service, &s.Group)
			if err != nil {
				return err
			}
			a.matches[k].add(mr)
		}
		if len(s.Buckets) > 0 {
			br, err := matchRule(routeName, i, source, bucketExtras(s.Buckets), prefix, service, &s.Group)
			if err != nil {
				return err
			}
			a.buckets[k].add(br)
		}
	}
	if !a.selectable {
		return nil
	}
	pr, err := matchRule(routeName, i, original, nameExtras(experimentalv1.SelectProduction), "", "", nil)
	if err != nil {
		return err
	}
	pr.BackendRefs = original.DeepCopy().BackendRefs
	pr.Filters = setResponseHeader(pr.Filters, servedByHeader, experimentalv1.SelectProduction)
	a.production.add(pr)
	return nil
}

// named returns the rules in the order in which they follow the platform's.
func (a *experimentRules) named() []gatewayv1.HTTPRouteRule {
	return namedRules(slices.Concat(a.names, []addedRules{a.production}, a.matches, a.buckets))
}

// addedRules are the rules of one kind that one owner, an experiment or
// productionRules, has on a route.
type addedRules struct {
	owner string
	rules []gatewayv1.HTTPRouteRule
}

// add puts the matches of rule into an earlier rule with the same filters,
// timeouts and backends, or else adds rule, since a route holds few rules. A rule
// whose filter replaces the matched path prefix can have only one match, so it
// becomes one rule per match.
func (a *addedRules) add(rule gatewayv1.HTTPRouteRule) {
	if replacesPrefix(rule) {
		for _, m := range rule.Matches {
			single := *rule.DeepCopy()
			single.Matches = []gatewayv1.HTTPRouteMatch{m}
			a.rules = append(a.rules, single)
		}
		return
	}
	for i := range a.rules {
		r := &a.rules[i]
		if len(r.Matches)+len(rule.Matches) <= maxRuleMatches &&
			equality.Semantic.DeepEqual(r.Filters, rule.Filters) &&
			equality.Semantic.DeepEqual(r.Timeouts, rule.Timeouts) &&
			equality.Semantic.DeepEqual(r.BackendRefs, rule.BackendRefs) {
			r.Matches = append(r.Matches, rule.Matches...)
			return
		}
	}
	a.rules = append(a.rules, rule)
}

// replacesPrefix reports whether a filter of rule, or of one of its backends,
// replaces the path prefix that the rule matched.
func replacesPrefix(rule gatewayv1.HTTPRouteRule) bool {
	replaces := func(f gatewayv1.HTTPRouteFilter) bool {
		return f.URLRewrite != nil && f.URLRewrite.Path != nil &&
			f.URLRewrite.Path.Type == gatewayv1.PrefixMatchHTTPPathModifier
	}
	return slices.ContainsFunc(rule.Filters, replaces) ||
		slices.ContainsFunc(rule.BackendRefs, func(ref gatewayv1.HTTPBackendRef) bool {
			return slices.ContainsFunc(ref.Filters, replaces)
		})
}

// namedRules returns the rules of groups in their order, each named
// expo-OWNER-N, by which cleanup finds them. N counts the owner's rules.
func namedRules(groups []addedRules) []gatewayv1.HTTPRouteRule {
	var rules []gatewayv1.HTTPRouteRule
	count := map[string]int{}
	for _, g := range groups {
		for _, rule := range g.rules {
			rule.Name = new(gatewayv1.SectionName(fmt.Sprintf("expo-%s-%d", g.owner, count[g.owner])))
			count[g.owner]++
			rules = append(rules, rule)
		}
	}
	return rules
}

// nameExtras returns the header matches of the requests that choose one of names.
func nameExtras(names ...string) []gatewayv1.HTTPHeaderMatch {
	extras := make([]gatewayv1.HTTPHeaderMatch, len(names))
	for i, name := range names {
		extras[i] = gatewayv1.HTTPHeaderMatch{
			Type: new(gatewayv1.HeaderMatchExact), Name: selectHeader, Value: name,
		}
	}
	return extras
}

// setResponseHeader returns filters with a response header set. A rule can have
// one filter that modifies response headers, so an existing one is extended.
func setResponseHeader(filters []gatewayv1.HTTPRouteFilter, name, value string) []gatewayv1.HTTPRouteFilter {
	header := gatewayv1.HTTPHeader{Name: gatewayv1.HTTPHeaderName(name), Value: value}
	for i := range filters {
		if m := filters[i].ResponseHeaderModifier; m != nil {
			m.Set = append(slices.DeleteFunc(m.Set, func(h gatewayv1.HTTPHeader) bool {
				return strings.EqualFold(string(h.Name), name)
			}), header)
			return filters
		}
	}
	return append(filters, gatewayv1.HTTPRouteFilter{
		Type:                   gatewayv1.HTTPRouteFilterResponseHeaderModifier,
		ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{Set: []gatewayv1.HTTPHeader{header}},
	})
}

// checkEdgeRoute returns a configuration error unless route is marked as the
// edge and every rule strips the inbound tag. The platform owner writes the
// strip; the controller checks it, and on the rules it weights moves it to the
// production refs while the experiment runs.
func checkEdgeRoute(route *gatewayv1.HTTPRoute) error {
	if route.Annotations[annotationTagRole] != tagRoleEdge {
		return configErrorf("HTTPRoute %s needs annotation %s: %s to serve an experimentGroup",
			route.Name, annotationTagRole, tagRoleEdge)
	}
	for i, rule := range route.Spec.Rules {
		if !stripsTag(rule) {
			return configErrorf("HTTPRoute %s rule %d does not remove the inbound %s and %s headers",
				route.Name, i, groupHeader, groupBaggage)
		}
	}
	return nil
}

// stripsTag reports whether rule has a request header filter that removes both
// the promoted header and the baggage header.
func stripsTag(rule gatewayv1.HTTPRouteRule) bool {
	for _, f := range rule.Filters {
		if f.Type != gatewayv1.HTTPRouteFilterRequestHeaderModifier || f.RequestHeaderModifier == nil {
			continue
		}
		rm := f.RequestHeaderModifier.Remove
		if slices.Contains(rm, groupHeader) && slices.Contains(rm, groupBaggage) {
			return true
		}
	}
	return false
}

// isHeaderModifier reports whether f is a request header filter. Gateway API
// allows at most one in a rule's or a backend ref's filters.
func isHeaderModifier(f gatewayv1.HTTPRouteFilter) bool {
	return f.Type == gatewayv1.HTTPRouteFilterRequestHeaderModifier && f.RequestHeaderModifier != nil
}

// refStripFilter removes the inbound tag. Expo puts it on each production ref
// of a rule that a grouped experiment weights.
func refStripFilter() gatewayv1.HTTPRouteFilter {
	return gatewayv1.HTTPRouteFilter{
		Type:                  gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Remove: []string{groupHeader, groupBaggage}},
	}
}

// isRefStripFilter reports whether f is exactly the filter refStripFilter makes.
func isRefStripFilter(f gatewayv1.HTTPRouteFilter) bool {
	if !isHeaderModifier(f) {
		return false
	}
	m := f.RequestHeaderModifier
	return len(m.Set) == 0 && len(m.Add) == 0 && slices.Equal(m.Remove, []string{groupHeader, groupBaggage})
}

// moveStripToRefs takes the tag strip off a weighted rule and puts it on each
// of the rule's production refs, before the experiment ref is added.
//
// A strip on the rule and a tag set on the experiment ref act on the same
// headers at two levels. Envoy, and so Envoy Gateway, applies the less
// specific rule level last by default, so the strip would remove the tag the
// ref had just set. With the strip on the production refs, the remove and the
// set sit at the same level, and each request gets exactly one of them. The
// rule's other header changes stay on the rule.
func moveStripToRefs(routeName string, index int, rule *gatewayv1.HTTPRouteRule) error {
	for j, ref := range rule.BackendRefs {
		if slices.ContainsFunc(ref.Filters, isHeaderModifier) {
			return configErrorf("HTTPRoute %s rule %d backend %d (%s) has its own RequestHeaderModifier; "+
				"an experimentGroup puts the tag strip there, so move that filter to the rule",
				routeName, index, j, ref.Name)
		}
	}
	if k := slices.IndexFunc(rule.Filters, isHeaderModifier); k >= 0 {
		m := rule.Filters[k].RequestHeaderModifier.DeepCopy()
		m.Remove = slices.DeleteFunc(m.Remove, func(name string) bool {
			return name == groupHeader || name == groupBaggage
		})
		if len(m.Remove) == 0 {
			m.Remove = nil
		}
		filters := slices.Clone(rule.Filters)
		if len(m.Set) == 0 && len(m.Add) == 0 && len(m.Remove) == 0 {
			filters = slices.Delete(filters, k, k+1)
		} else {
			filters[k].RequestHeaderModifier = m
		}
		if len(filters) == 0 {
			filters = nil
		}
		rule.Filters = filters
	}
	for j := range rule.BackendRefs {
		rule.BackendRefs[j].Filters = append(slices.Clone(rule.BackendRefs[j].Filters), refStripFilter())
	}
	return nil
}

// restoreRuleStrip undoes moveStripToRefs: when a production ref carries the
// strip that Expo added, it is removed from every ref and the rule removes the
// inbound tag again, in its own header filter if it has one.
func restoreRuleStrip(rule *gatewayv1.HTTPRouteRule) {
	moved := false
	for j := range rule.BackendRefs {
		ref := &rule.BackendRefs[j]
		if !slices.ContainsFunc(ref.Filters, isRefStripFilter) {
			continue
		}
		moved = true
		ref.Filters = slices.DeleteFunc(ref.Filters, isRefStripFilter)
		if len(ref.Filters) == 0 {
			ref.Filters = nil
		}
	}
	if !moved {
		return
	}
	k := slices.IndexFunc(rule.Filters, isHeaderModifier)
	if k < 0 {
		rule.Filters = append([]gatewayv1.HTTPRouteFilter{refStripFilter()}, rule.Filters...)
		return
	}
	// The names go first, where a platform strip usually lists them, so a
	// route written that way reads back as it was.
	m := rule.Filters[k].RequestHeaderModifier
	var names []string
	for _, name := range []string{groupHeader, groupBaggage} {
		if !slices.Contains(m.Remove, name) {
			names = append(names, name)
		}
	}
	m.Remove = append(names, m.Remove...)
}

// routeRole returns the tag role the platform owner gave route, or "".
func routeRole(route *gatewayv1.HTTPRoute) string {
	return route.Annotations[annotationTagRole]
}

// internalRouteFor returns the one internal route that lists host. A grouped
// experiment needs it, since its tagged requests are routed there.
func internalRouteFor(routes []gatewayv1.HTTPRoute, host string) (*gatewayv1.HTTPRoute, error) {
	var found []string
	var route *gatewayv1.HTTPRoute
	for i := range routes {
		if routeRole(&routes[i]) == tagRoleInternal && routeServesHost(&routes[i], host) {
			route = &routes[i]
			found = append(found, route.Name)
		}
	}
	switch len(found) {
	case 0:
		return nil, configErrorf("experimentGroup needs an HTTPRoute annotated %s: %s that lists host %s",
			annotationTagRole, tagRoleInternal, host)
	case 1:
		return route, nil
	default:
		slices.Sort(found)
		return nil, configErrorf("several internal HTTPRoutes list host %s: %s; split mode needs exactly one",
			host, strings.Join(found, ", "))
	}
}

// ownsRule reports whether rule is one of exp's rules, named expo-NAME-N with
// N a decimal index. A plain prefix match would also take the rules of an
// experiment whose name extends NAME, such as checkout-v2 for checkout. Here the
// text after expo-NAME- must be only digits, so no other name can match.
func ownsRule(rule gatewayv1.HTTPRouteRule, exp *experimentalv1.Experiment) bool {
	if rule.Name == nil {
		return false
	}
	rest, ok := strings.CutPrefix(string(*rule.Name), matchRuleNamePrefix(exp))
	return ok && isDigits(rest)
}

// ruleExperiment returns the name of the experiment that rule was added for, by
// its name expo-NAME-N, or "" for a rule of the platform.
func ruleExperiment(rule gatewayv1.HTTPRouteRule) string {
	if rule.Name == nil {
		return ""
	}
	rest, ok := strings.CutPrefix(string(*rule.Name), "expo-")
	if !ok {
		return ""
	}
	cut := strings.LastIndexByte(rest, '-')
	if cut <= 0 || !isDigits(rest[cut+1:]) {
		return ""
	}
	return rest[:cut]
}

// hasTagRules reports whether route holds tag rules of exp.
func hasTagRules(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) bool {
	return slices.ContainsFunc(route.Spec.Rules, func(r gatewayv1.HTTPRouteRule) bool {
		return ownsRule(r, exp)
	})
}

// applyTagRules adds the per-hop variant rules of exp to an internal route. For
// each rule with backends, a copy of its matches also requires the group header
// with the group's value and routes only to the experiment Service. Requests
// without the tag fall through to the route's production rules. The tag is set
// upstream, at the edge, so the experiment ref sets nothing. Callers remove the
// old rules first with stripTagRules.
//
// Several experiments can have tag rules on the route. They copy the platform's
// rules only, and follow them in order of the experiments' names. Without a fixed
// order, each experiment's pass would move its rules to the end, and the write
// would start the other's pass.
func applyTagRules(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) error {
	service := serviceNameFor(exp)
	prefix := matchRuleNamePrefix(exp)
	extra := gatewayv1.HTTPHeaderMatch{
		Type:  new(gatewayv1.HeaderMatchExact),
		Name:  groupHeader,
		Value: *exp.Spec.ExperimentGroup,
	}
	var platform, tagRules []gatewayv1.HTTPRouteRule
	for _, rule := range route.Spec.Rules {
		if ruleExperiment(rule) == "" {
			platform = append(platform, rule)
		} else {
			tagRules = append(tagRules, rule)
		}
	}
	others := len(tagRules)
	for i := range platform {
		rule := &platform[i]
		if len(rule.BackendRefs) == 0 {
			continue // A redirect has no backend to route tagged requests to.
		}
		mr, err := matchRule(route.Name, i, rule, []gatewayv1.HTTPHeaderMatch{extra}, prefix, service, nil)
		if err != nil {
			return err
		}
		tagRules = append(tagRules, mr)
	}
	if len(tagRules) == others {
		return configErrorf("HTTPRoute %s has no rule with backends to route tagged requests to", route.Name)
	}
	if n := len(platform) + len(tagRules); n > maxRouteRules {
		return configErrorf("HTTPRoute %s would need %d rules for the tag rules; Gateway API allows %d",
			route.Name, n, maxRouteRules)
	}
	slices.SortStableFunc(tagRules, func(a, b gatewayv1.HTTPRouteRule) int {
		return strings.Compare(ruleExperiment(a), ruleExperiment(b))
	})
	route.Spec.Rules = append(platform, tagRules...)
	return nil
}

// stripTagRules removes the tag rules of exp from route. Other rules are kept
// as they are, so applying the rules again after a strip gives the same route.
func stripTagRules(route *gatewayv1.HTTPRoute, exp *experimentalv1.Experiment) {
	route.Spec.Rules = slices.DeleteFunc(slices.Clone(route.Spec.Rules), func(r gatewayv1.HTTPRouteRule) bool {
		return ownsRule(r, exp)
	})
}

// weightOf returns a backend ref's weight; Gateway API defaults it to 1.
func weightOf(ref gatewayv1.HTTPBackendRef) int32 { return weightOr1(ref.Weight) }

// weightOr1 returns the weight, or the Gateway API default when it is unset.
func weightOr1(weight *int32) int32 {
	if weight == nil {
		return 1
	}
	return *weight
}

// experimentBackendRef refers to the experiment Service. Group and kind are set
// to their defaults, so the ref reads back from the API server unchanged and an
// unchanged spec writes nothing. When group is set, the ref also sets the group
// tag on the requests it receives, so only the branch that selects a request
// into the experiment tags it. Production refs never set the tag.
func experimentBackendRef(service string, weight int32, group *string) gatewayv1.HTTPBackendRef {
	ref := gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
		BackendObjectReference: gatewayv1.BackendObjectReference{
			Group: new(gatewayv1.Group("")),
			Kind:  new(gatewayv1.Kind("Service")),
			Name:  gatewayv1.ObjectName(service),
			Port:  new(gatewayv1.PortNumber(experimentServicePort)),
		},
		Weight: new(weight),
	}}
	if group != nil && *group != "" {
		ref.Filters = []gatewayv1.HTTPRouteFilter{groupTagFilter(*group)}
	}
	return ref
}

// groupTagFilter sets the group tag: the promoted header, and baggage holding
// the group entry, which the carrier forwards to the next hop. Both are set,
// not added, so a value the client sent is replaced; the edge drops inbound
// baggage whole on every other branch too.
func groupTagFilter(group string) gatewayv1.HTTPRouteFilter {
	return gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Set: []gatewayv1.HTTPHeader{
				{Name: groupHeader, Value: group},
				{Name: groupBaggage, Value: groupBaggageKey + "=" + group},
			},
		},
	}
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
// Gateway API precedence; filters and timeouts are copied too. The experiment
// ref sets the group tag when group is set.
func matchRule(routeName string, index int, rule *gatewayv1.HTTPRouteRule, extras []gatewayv1.HTTPHeaderMatch,
	namePrefix, service string, group *string) (gatewayv1.HTTPRouteRule, error) {
	base := rule.Matches
	if len(base) == 0 {
		base = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/"),
		}}}
	}
	if n := len(base) * len(extras); n > maxRuleMatches {
		return gatewayv1.HTTPRouteRule{}, configErrorf(
			"HTTPRoute %s rule %d would need %d matches for an experiment; Gateway API allows %d",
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
		BackendRefs: []gatewayv1.HTTPBackendRef{experimentBackendRef(service, 1, group)},
	}, nil
}
