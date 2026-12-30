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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TrafficBackendExternal is the backend that the status of an experiment with
// router: external names. A cluster cannot be set to it.
const TrafficBackendExternal = "external"

// What Expo publishes on the Service of an experiment with router: external,
// for the proxy that routes its host. Releases may add keys, but the meaning of
// these is fixed, since other programs read them.
const (
	// labelRouter selects the Services to read. Its value is routerExternal.
	labelRouter = "expo.aleynikov.org/router"
	// annotationHost is the host whose traffic is divided.
	annotationHost = "expo.aleynikov.org/host"
	// annotationTrafficPercent is the share, a whole number from 0 to 100.
	annotationTrafficPercent = "expo.aleynikov.org/traffic-percent"
	// annotationWithdrawnAt is when the share last fell to 0, in RFC 3339. It
	// is for Expo itself: the pods stay for the drain time after it.
	annotationWithdrawnAt = "expo.aleynikov.org/withdrawn-at"
)

// noShare is the published share of an experiment that must get no traffic.
const noShare = "0"

// DefaultExternalRouterDrain is how long the pods of an experiment with an
// external router stay after its share became 0, unless the manager sets
// another time.
const DefaultExternalRouterDrain = 30 * time.Second

// externalRouter publishes the share of an experiment on its Service, for a
// proxy that Expo does not configure. It writes no routing.
type externalRouter struct {
	r *ExperimentReconciler
}

func (e *externalRouter) Name() string { return TrafficBackendExternal }

// ReconcileSplit removes the routing that the backend of the cluster has for
// exp, and then publishes the share. The share is 0 when another experiment on
// the host is routed by that backend, and while no pod of exp is ready.
func (e *externalRouter) ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	if exp.Spec.Host == nil || *exp.Spec.Host == "" {
		return configErrorf("spec.host is required with router: external")
	}
	cluster := e.r.trafficRouter()
	if err := cluster.CleanupSplit(ctx, exp); err != nil {
		return fmt.Errorf("failed to remove the routing of the %s backend: %w", cluster.Name(), err)
	}
	share := trafficShare(exp)
	refused := e.r.checkRouterConflict(ctx, exp)
	if refused == nil && !e.r.podsServe(ctx, exp) {
		refused = workloadNotReady(exp)
	}
	if refused != nil {
		share = 0
	}
	if err := e.r.publishShare(ctx, exp, share); err != nil {
		return err
	}
	return refused
}

// CleanupSplit sets the published share to 0.
func (e *externalRouter) CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	_, err := e.r.withdrawShare(ctx, exp)
	return err
}

// routerFor returns the router of exp: the external one when its spec asks for
// it, and that of the cluster otherwise.
func (r *ExperimentReconciler) routerFor(exp *experimentalv1.Experiment) TrafficRouter {
	if experimentalv1.RoutedExternally(&exp.Spec) {
		return &externalRouter{r: r}
	}
	return r.trafficRouter()
}

// routedExternally reports whether an external router divides the traffic of
// exp now. For a routed experiment that is what its last pass did, not what a
// newer spec asks for.
func routedExternally(exp *experimentalv1.Experiment) bool {
	if routed(exp) && exp.Status.Traffic != nil {
		return exp.Status.Traffic.Backend == TrafficBackendExternal
	}
	return experimentalv1.RoutedExternally(&exp.Spec)
}

// checkRouterConflict refuses exp when another experiment takes a share of its
// host through the other kind of router. The two shares would apply one after
// the other, so neither would be right. An experiment without a percentage
// divides nothing.
func (r *ExperimentReconciler) checkRouterConflict(ctx context.Context, exp *experimentalv1.Experiment) error {
	if trafficShare(exp) == 0 {
		return nil
	}
	members, err := r.hostMembers(ctx, exp)
	if err != nil {
		return err
	}
	external := experimentalv1.RoutedExternally(&exp.Spec)
	for _, m := range members {
		if heldShare(m) == 0 || routedExternally(m) == external {
			continue
		}
		theirs, ours := TrafficBackendExternal+" router", r.trafficRouter().Name()+" backend"
		if external {
			theirs, ours = ours, theirs
		}
		return configErrorWithReason(reasonRouterConflict, "experiment %s takes its share of host %s through the %s, "+
			"so this one cannot use the %s; use the same router, or trafficPercent: 0",
			m.Name, *exp.Spec.Host, theirs, ours)
	}
	return nil
}

// experimentService returns the Service that selects the pods of exp.
func experimentService(exp *experimentalv1.Experiment, targetPort intstr.IntOrString) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      serviceNameFor(exp),
			Namespace: exp.Namespace,
			Labels:    ownedLabels(exp),
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{experimentNameLabelKey: exp.Name},
			Ports:    []corev1.ServicePort{{Port: experimentServicePort, TargetPort: targetPort}},
		},
	}
}

// applyShare applies the Service of exp with host and share. withdrawnAt is
// empty for a share above 0, and for one that never was.
func (r *ExperimentReconciler) applyShare(ctx context.Context, exp *experimentalv1.Experiment,
	targetPort intstr.IntOrString, host, share, withdrawnAt string) error {
	service := experimentService(exp, targetPort)
	service.Labels[labelRouter] = string(experimentalv1.RouterExternal)
	service.Annotations = map[string]string{annotationHost: host, annotationTrafficPercent: share}
	if withdrawnAt != "" {
		service.Annotations[annotationWithdrawnAt] = withdrawnAt
	}
	if err := r.applyOwned(ctx, exp, service); err != nil {
		return fmt.Errorf("failed to publish the share on Service %s: %w", service.Name, err)
	}
	return nil
}

// publishShare applies the Service of exp with its host and share.
func (r *ExperimentReconciler) publishShare(ctx context.Context, exp *experimentalv1.Experiment, share int32) error {
	withdrawnAt := ""
	if share == 0 {
		current, err := r.publishedService(ctx, exp)
		if err != nil {
			return err
		}
		if current != nil {
			withdrawnAt = r.withdrawnAt(current)
		}
	}
	return r.applyShare(ctx, exp, intstr.FromInt32(r.servicePort(ctx, exp)),
		*exp.Spec.Host, strconv.Itoa(int(share)), withdrawnAt)
}

// withdrawnAt returns the time to record on service when its share is 0: the
// one that it has, or the present when the share falls now. It is empty when
// the share was never above 0.
func (r *ExperimentReconciler) withdrawnAt(service *corev1.Service) string {
	recorded := service.Annotations[annotationWithdrawnAt]
	if service.Annotations[annotationTrafficPercent] == noShare {
		if _, err := time.Parse(time.RFC3339, recorded); err == nil || recorded == "" {
			return recorded
		}
	}
	// The format has whole seconds, so the time is rounded up. A wait that is
	// counted from it is then never too short.
	return r.clock().Add(time.Second - time.Nanosecond).UTC().Truncate(time.Second).Format(time.RFC3339)
}

// withdrawShare sets the share that the Service of exp publishes to 0, and
// returns how long the external router may still send requests by the former
// share. The pods and the Service must stay until then. It returns 0 for an
// experiment that publishes none, or never published one above 0.
func (r *ExperimentReconciler) withdrawShare(ctx context.Context,
	exp *experimentalv1.Experiment) (time.Duration, error) {
	service, err := r.publishedService(ctx, exp)
	if err != nil || service == nil {
		return 0, err
	}
	at := r.withdrawnAt(service)
	if at != service.Annotations[annotationWithdrawnAt] || service.Annotations[annotationTrafficPercent] != noShare {
		var port intstr.IntOrString
		if len(service.Spec.Ports) > 0 {
			port = service.Spec.Ports[0].TargetPort
		}
		if err := r.applyShare(ctx, exp, port, service.Annotations[annotationHost], noShare, at); err != nil {
			return 0, err
		}
		logf.FromContext(ctx).Info("Withdrew the published share of Experiment", "experiment", exp.Name,
			"service", service.Name)
	}
	if at == "" {
		return 0, nil
	}
	since, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return 0, fmt.Errorf("failed to read %s of Service %s: %w", annotationWithdrawnAt, service.Name, err)
	}
	// A time in the future, from another clock, must not hold the pods for
	// longer than the drain time.
	drain := r.externalRouterDrain()
	return max(0, min(drain, since.Add(drain).Sub(r.clock()))), nil
}

// withdrawRouting takes exp out of traffic, whichever router it uses or used
// before its last change. It returns how long an external router may still send
// requests, see withdrawShare.
func (r *ExperimentReconciler) withdrawRouting(ctx context.Context,
	exp *experimentalv1.Experiment) (time.Duration, error) {
	drain, err := r.withdrawShare(ctx, exp)
	if err != nil {
		return 0, err
	}
	router := r.trafficRouter()
	if err := router.CleanupSplit(ctx, exp); err != nil {
		return 0, fmt.Errorf("%s backend: %w", router.Name(), err)
	}
	return drain, nil
}

// leaveSplitMode undoes the split routing left from an earlier spec of exp.
func (r *ExperimentReconciler) leaveSplitMode(ctx context.Context, exp *experimentalv1.Experiment) error {
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		return err
	}
	if exp.Spec.Router != "" {
		return nil
	}
	return r.unpublishShare(ctx, exp)
}

// refuseTraffic takes exp, which is over the budget of its host, out of
// traffic. With an external router its Service says so, even if it had none
// before.
func (r *ExperimentReconciler) refuseTraffic(ctx context.Context, exp *experimentalv1.Experiment) error {
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		return err
	}
	if !experimentalv1.RoutedExternally(&exp.Spec) {
		return nil
	}
	return r.publishShare(ctx, exp, 0)
}

// unpublishShare removes the share from the Service of an experiment that is no
// longer routed externally. The caller has withdrawn it. The Service stays.
func (r *ExperimentReconciler) unpublishShare(ctx context.Context, exp *experimentalv1.Experiment) error {
	service, err := r.publishedService(ctx, exp)
	if err != nil || service == nil {
		return err
	}
	if err := r.applyOwned(ctx, exp, experimentService(exp, intstr.FromInt32(r.servicePort(ctx, exp)))); err != nil {
		return fmt.Errorf("failed to remove the share from Service %s: %w", service.Name, err)
	}
	return nil
}

// publishedService returns the Service of exp when it publishes a share, and
// nil otherwise. An experiment that names a router is read from the API server,
// because the cache may not show yet what the last pass published. For any
// other the cache is enough: the share can only be left from an earlier spec.
func (r *ExperimentReconciler) publishedService(ctx context.Context,
	exp *experimentalv1.Experiment) (*corev1.Service, error) {
	reader := client.Reader(r.Client)
	if exp.Spec.Router != "" {
		reader = r.reader()
	}
	service := &corev1.Service{}
	key := client.ObjectKey{Namespace: exp.Namespace, Name: serviceNameFor(exp)}
	if err := reader.Get(ctx, key, service); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read Service %s: %w", key.Name, err)
	}
	_, labeled := service.Labels[labelRouter]
	_, shared := service.Annotations[annotationTrafficPercent]
	if !ownsObject(exp, service) || (!labeled && !shared) {
		return nil, nil
	}
	return service, nil
}

// externalRouterDrain returns the time that the pods of an experiment with an
// external router stay after its share became 0.
func (r *ExperimentReconciler) externalRouterDrain() time.Duration {
	if r.ExternalRouterDrain == nil {
		return DefaultExternalRouterDrain
	}
	return *r.ExternalRouterDrain
}

// clock returns the present, or the time that a test sets.
func (r *ExperimentReconciler) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// clusterMembers returns those of members that the backend of the cluster
// routes. It divides a host only among them.
func clusterMembers(members []*experimentalv1.Experiment) []*experimentalv1.Experiment {
	var routed []*experimentalv1.Experiment
	for _, m := range members {
		if !routedExternally(m) {
			routed = append(routed, m)
		}
	}
	return routed
}

// describeRouting returns the reason and the message of TrafficRouted for a
// split that is in place.
func (r *ExperimentReconciler) describeRouting(exp *experimentalv1.Experiment) (reason, message string) {
	if !experimentalv1.RoutedExternally(&exp.Spec) {
		return "TrafficReady", fmt.Sprintf("Traffic routing configured for mode: %s (backend: %s)",
			exp.Spec.Traffic, r.trafficRouter().Name())
	}
	return reasonDelegated, fmt.Sprintf("Published a share of %d%% for host %s on Service %s; Expo does not see whether the external "+
		"router applies it", trafficShare(exp), *exp.Spec.Host, serviceNameFor(exp))
}
