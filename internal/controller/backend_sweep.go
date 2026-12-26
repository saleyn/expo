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
	"strings"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// sweepRetryInterval is how long the sweep waits before it tries again after
// an error.
const sweepRetryInterval = 30 * time.Second

// runSweep runs sweepOtherBackend once when the manager starts, as the
// leader, and retries it until it succeeds or the manager stops.
func (r *ExperimentReconciler) runSweep(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("backend-sweep")
	_ = wait.PollUntilContextCancel(ctx, sweepRetryInterval, true, func(ctx context.Context) (bool, error) {
		if err := r.sweepOtherBackend(ctx); err != nil {
			log.Error(err, "Failed to remove routing left by the other traffic backend")
			return false, nil
		}
		return true, nil
	})
	return nil
}

// sweepOtherBackend removes split routing that the backend this manager does
// not use left behind, so a change of --traffic-backend does not leave an
// experiment routed twice, or a production route weighted toward a Service
// that is deleted later. The router in use never looks at the other
// backend's objects, so nothing else would remove them.
func (r *ExperimentReconciler) sweepOtherBackend(ctx context.Context) error {
	if r.TrafficBackend == TrafficBackendGateway {
		return r.sweepCanaryIngresses(ctx)
	}
	return r.sweepRouteSplits(ctx)
}

// sweepCanaryIngresses deletes the canary Ingresses that the nginx backend
// created for experiments. Only Ingresses that an Experiment controls are
// deleted, so a synced-mode canary, which Git owns, is left alone.
func (r *ExperimentReconciler) sweepCanaryIngresses(ctx context.Context) error {
	list := &networkingv1.IngressList{}
	if err := r.List(ctx, list, client.MatchingLabels{experimentLabelKey: labelValueTrue}); err != nil {
		return err
	}
	for i := range list.Items {
		ing := &list.Items[i]
		owner := metav1.GetControllerOf(ing)
		if owner == nil || owner.Kind != "Experiment" ||
			!strings.HasPrefix(owner.APIVersion, experimentalv1.GroupVersion.Group+"/") ||
			!strings.HasSuffix(ing.Name, "-canary") {
			continue
		}
		if err := r.Delete(ctx, ing); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		logf.FromContext(ctx).Info("Deleted canary Ingress left by the nginx backend",
			"ingress", ing.Name, "namespace", ing.Namespace)
	}
	return nil
}

// sweepRouteSplits undoes every experiment's change to HTTPRoutes, which the
// gateway backend made. The routes are read from the API server, so the nginx
// backend starts no HTTPRoute informer, and a cluster without the kind has
// nothing to undo.
func (r *ExperimentReconciler) sweepRouteSplits(ctx context.Context) error {
	routes := &gatewayv1.HTTPRouteList{}
	if err := r.reader().List(ctx, routes); err != nil {
		if meta.IsNoMatchError(err) {
			return nil
		}
		return err
	}
	byNamespace := map[string][]gatewayv1.HTTPRoute{}
	names := map[string]map[string]bool{}
	for _, route := range routes.Items {
		byNamespace[route.Namespace] = append(byNamespace[route.Namespace], route)
		for _, name := range splitExperimentsOn(&route) {
			if names[route.Namespace] == nil {
				names[route.Namespace] = map[string]bool{}
			}
			names[route.Namespace][name] = true
		}
	}
	g := &gatewayRouter{r: r}
	for namespace, experiments := range names {
		for name := range experiments {
			gone := &experimentalv1.Experiment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
			if err := g.cleanupRoutes(ctx, byNamespace[namespace], gone); err != nil {
				return err
			}
			logf.FromContext(ctx).Info("Removed split routing left by the gateway backend",
				"experiment", name, "namespace", namespace)
		}
	}
	return nil
}

// splitExperimentsOn returns the names of the experiments that changed route:
// the one its split record names, and those whose rules it carries, named
// expo-NAME-N.
func splitExperimentsOn(route *gatewayv1.HTTPRoute) []string {
	var names []string
	if rec := readSplitRecord(route); rec != nil && rec.Experiment != "" {
		names = append(names, rec.Experiment)
	}
	for _, rule := range route.Spec.Rules {
		if rule.Name == nil {
			continue
		}
		rest, ok := strings.CutPrefix(string(*rule.Name), "expo-")
		if !ok {
			continue
		}
		cut := strings.LastIndexByte(rest, '-')
		if cut <= 0 || !isDigits(rest[cut+1:]) {
			continue
		}
		names = append(names, rest[:cut])
	}
	return names
}

// isDigits reports whether s is a non-empty run of decimal digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
