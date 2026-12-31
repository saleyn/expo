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

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TrafficRouter is the data plane behind split mode. The reconciler creates the
// experiment Service itself, since every backend routes to it; a router owns
// only the object that weights a host's traffic between production and that
// Service. The operator picks one router for the whole manager, so the
// experiment file never names a backend. An experiment with router: external
// uses externalRouter instead, see routerFor.
type TrafficRouter interface {
	// Name identifies the backend in logs and status messages.
	Name() string
	// ReconcileSplit creates or updates the weighted routing for exp, from its
	// host, trafficPercent and match fields. It must be idempotent. A backend
	// that weights an existing route records it in exp.Status.Traffic.Route.
	ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error
	// CleanupSplit removes the routing that ReconcileSplit created. A backend
	// that could not put an existing route back as it was says so in the
	// RestoreSkipped condition of exp, see reportRestoreSkipped. It is called
	// before the experiment Service is deleted, so traffic stops reaching the
	// experiment before its backend goes, and it succeeds when nothing is left.
	CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error
}

// Reasons of the TrafficRouted condition for errors that are not failed API
// calls.
const (
	// reasonTrafficConfigError is the default reason of a trafficConfigError.
	reasonTrafficConfigError = "TrafficConfigError"
	// reasonNoMatchingRoute means no HTTPRoute lists the experiment's host.
	reasonNoMatchingRoute = "NoMatchingRoute"
	// reasonNoMatchingIngress means no production Ingress serves the
	// experiment's host, so ingress-nginx has nothing to split.
	reasonNoMatchingIngress = "NoMatchingIngress"
	// reasonParentNotAccepted means no parent Gateway accepts the route, so
	// the experiment's weights are not on it.
	reasonParentNotAccepted = "ParentNotAccepted"
	// reasonParentNotProgrammed means a parent accepts the route, but the
	// parent Gateway, or the listener the route names, is not Programmed, so
	// the route carries no traffic yet.
	reasonParentNotProgrammed = "ParentNotProgrammed"
	// reasonWorkloadNotReady means no pod of the experiment is ready, so
	// its Service would fail every request it got and the split is not
	// written.
	reasonWorkloadNotReady = "WorkloadNotReady"
	// reasonCRDsMissing means the cluster stopped serving the HTTPRoute kind
	// after the manager started.
	reasonCRDsMissing = "CRDsMissing"
	// reasonHostBudgetExceeded means the split traffic already routed to the
	// experiment's host, with its own share, would exceed the per-host budget.
	reasonHostBudgetExceeded = "HostBudgetExceeded"
	// reasonSplitByConflict means another experiment divides the host by user
	// while this one divides it by request, or the other way round.
	reasonSplitByConflict = "SplitByConflict"
	// reasonRouterConflict means another experiment takes a share of the host
	// through an external router while this one uses the backend of the
	// cluster, or the other way round.
	reasonRouterConflict = "RouterConflict"
	// reasonSplitterNotReady means the experiment shares its host with others,
	// and the splitter that divides the traffic among them has no ready pod, or
	// still has pods that do not know the experiment.
	reasonSplitterNotReady = "SplitterNotReady"
	// reasonTrafficError means a call to the API server failed.
	reasonTrafficError = "TrafficError"
)

// reasonDelegated is the reason of TrafficRouted when the share is published
// for an external router, which Expo does not see.
const reasonDelegated = "Delegated"

// reasonRouteChanged is the reason of the RestoreSkipped condition: another
// writer changed the production route while an experiment was on it.
const reasonRouteChanged = "RouteChanged"

// waitingReasons are the reasons that leave an experiment Pending rather than
// Failed: the split waits for something that is expected to happen, and a
// watch reconciles the experiment when it does.
var waitingReasons = map[string]bool{
	reasonWorkloadNotReady:    true,
	reasonParentNotAccepted:   true,
	reasonParentNotProgrammed: true,
	reasonSplitterNotReady:    true,
}

// nothingToUndoReasons are the reasons of a configuration error that need no
// cleanup of earlier routing. ingress-nginx ignores the canary of a host that no
// production Ingress serves, and routes of a kind that is gone are gone too.
var nothingToUndoReasons = map[string]bool{
	reasonNoMatchingIngress: true,
	reasonCRDsMissing:       true,
}

// trafficConfigError is a split-mode error that the cluster's configuration or
// the experiment's spec causes, rather than a failed API call: no route for the
// host, or a field the backend cannot honor. The reconciler reports it with the
// condition reason it carries.
type trafficConfigError struct {
	reason string
	msg    string
}

func (e *trafficConfigError) Error() string { return e.msg }

// Reason returns the TrafficRouted condition reason for the error.
func (e *trafficConfigError) Reason() string {
	if e.reason == "" {
		return reasonTrafficConfigError
	}
	return e.reason
}

// configErrorf returns a trafficConfigError with the default reason.
func configErrorf(format string, args ...any) error {
	return configErrorWithReason(reasonTrafficConfigError, format, args...)
}

// configErrorWithReason returns a trafficConfigError with the given reason.
func configErrorWithReason(reason, format string, args ...any) error {
	return &trafficConfigError{reason: reason, msg: fmt.Sprintf(format, args...)}
}

// trafficRouter returns the router of the cluster's backend: Router when a
// test sets it, the gateway router for the gateway backend, and the ingress-nginx
// router otherwise, which is the default.
func (r *ExperimentReconciler) trafficRouter() TrafficRouter {
	switch {
	case r.Router != nil:
		return r.Router
	case r.TrafficBackend == TrafficBackendGateway:
		return &gatewayRouter{r: r}
	default:
		return &nginxRouter{r: r}
	}
}
