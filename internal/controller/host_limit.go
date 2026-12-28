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
	"fmt"
	"strconv"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// DefaultHostTrafficPercent is the total share of traffic that the split
// experiments on one host may take together, unless the host's operator allows
// another with annotationMaxTraffic. It limits the damage a bad version can do.
// The manager can be set to another default for its cluster, up to
// MaxDefaultHostTrafficPercent.
const DefaultHostTrafficPercent int32 = 20

// MaxDefaultHostTrafficPercent is the highest default a cluster can have, so that
// production keeps at least half of the traffic of every host. More than this is
// allowed for one application at a time, with annotationMaxTraffic.
const MaxDefaultHostTrafficPercent int32 = 50

// annotationMaxTraffic sets the traffic budget of the hosts of a production
// Ingress or HTTPRoute, as a whole percentage. It is on production's object and
// not on the Experiment, so that the one who runs the application decides to
// take the higher risk, and not the author of an experiment.
const annotationMaxTraffic = "expo.aleynikov.org/max-traffic-percent"

// hostLimit is the traffic budget of a host.
type hostLimit struct {
	percent int32
	// invalid describes an annotation that was ignored, or is empty.
	invalid string
}

// hostLimiter is a TrafficRouter that knows the production objects of a host,
// and so the budget that their operator allows.
type hostLimiter interface {
	hostLimit(ctx context.Context, namespace, host string) (hostLimit, error)
}

// hostLimitFor returns the traffic budget of exp's host.
func (r *ExperimentReconciler) hostLimitFor(ctx context.Context, exp *experimentalv1.Experiment) (hostLimit, error) {
	if l, ok := r.trafficRouter().(hostLimiter); ok {
		return l.hostLimit(ctx, exp.Namespace, *exp.Spec.Host)
	}
	return limitOf(nil, r.defaultHostTraffic()), nil
}

// defaultHostTraffic returns the budget of a host that has no annotation.
func (r *ExperimentReconciler) defaultHostTraffic() int32 {
	if r.HostTrafficPercent == nil {
		return DefaultHostTrafficPercent
	}
	return min(*r.HostTrafficPercent, MaxDefaultHostTrafficPercent)
}

// limitOf returns the budget that the production objects of a host allow. The
// lowest annotation counts when several have one. A value that is not a whole
// number from 0 to 100 allows nothing beyond byDefault, the budget without an
// annotation.
func limitOf(objs []client.Object, byDefault int32) hostLimit {
	limit := hostLimit{percent: byDefault}
	found := false
	for _, obj := range objs {
		raw, ok := obj.GetAnnotations()[annotationMaxTraffic]
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 || n > 100 {
			limit.invalid = fmt.Sprintf("annotation %s: %q on %s is not a whole number from 0 to 100",
				annotationMaxTraffic, raw, obj.GetName())
			n = int64(byDefault)
		}
		if !found || int32(n) < limit.percent {
			limit.percent = int32(n)
		}
		found = true
	}
	return limit
}

// hostLimit returns the budget that the production Ingresses of host allow.
func (n *nginxRouter) hostLimit(ctx context.Context, namespace, host string) (hostLimit, error) {
	prod, err := n.productionIngress(ctx, namespace, host)
	if err != nil {
		return hostLimit{}, err
	}
	return limitOf(prod.serving, n.r.defaultHostTraffic()), nil
}

// hostLimit returns the budget that the production HTTPRoutes of host allow.
func (g *gatewayRouter) hostLimit(ctx context.Context, namespace, host string) (hostLimit, error) {
	routes := &gatewayv1.HTTPRouteList{}
	if err := g.r.List(ctx, routes, client.InNamespace(namespace)); err != nil {
		if meta.IsNoMatchError(err) {
			return limitOf(nil, g.r.defaultHostTraffic()), nil // ReconcileSplit reports the missing kind.
		}
		return hostLimit{}, fmt.Errorf("failed to list HTTPRoutes: %w", err)
	}
	var objs []client.Object
	for i := range routes.Items {
		if route := &routes.Items[i]; routeServesHost(route, host) && routeRole(route) != tagRoleInternal {
			objs = append(objs, route)
		}
	}
	return limitOf(objs, g.r.defaultHostTraffic()), nil
}
