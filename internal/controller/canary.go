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
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	annotationCanary            = "nginx.ingress.kubernetes.io/canary"
	annotationCanaryWeight      = "nginx.ingress.kubernetes.io/canary-weight"
	annotationCanaryByHeader    = "nginx.ingress.kubernetes.io/canary-by-header"
	annotationCanaryHeaderValue = "nginx.ingress.kubernetes.io/canary-by-header-value"
	annotationCanaryByCookie    = "nginx.ingress.kubernetes.io/canary-by-cookie"
)

// TrafficBackendNginx names the ingress-nginx backend, the default.
const TrafficBackendNginx = "nginx"

// nginxRouter realizes split mode with an ingress-nginx canary Ingress. The
// canary routes only to the experiment Service; ingress-nginx merges it with the
// production Ingress for the same host and weights the two.
type nginxRouter struct {
	r *ExperimentReconciler
}

func (n *nginxRouter) Name() string { return TrafficBackendNginx }

// ReconcileSplit applies the canary routing for exp's host once a pod of the
// experiment is ready, and removes exp from it while none is. An experiment
// alone on its host gets a canary Ingress of its own. When others share the
// host, one canary Ingress sends their traffic to the host's splitter.
func (n *nginxRouter) ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	if !n.r.podsServe(ctx, exp) {
		if err := n.CleanupSplit(ctx, exp); err != nil {
			return err
		}
		return workloadNotReady(exp)
	}
	share := trafficShare(exp)
	if exp.Spec.Host == nil {
		if err := n.leaveShared(ctx, exp, ""); err != nil {
			return err
		}
		return n.applyCanary(ctx, exp, exp.Spec.Match, share)
	}

	host := *exp.Spec.Host
	if err := n.leaveShared(ctx, exp, host); err != nil {
		return err
	}
	members, err := n.r.hostMembers(ctx, exp)
	if err != nil {
		return err
	}
	members = clusterMembers(members)
	if !slices.ContainsFunc(members, holdsShare) {
		if err := n.deleteShared(ctx, exp.Namespace, host); err != nil {
			return err
		}
		if err := n.removeCanaries(ctx, exp.Namespace, host, exp); err != nil {
			return err
		}
		return n.applyCanary(ctx, exp, exp.Spec.Match, share)
	}
	backends, err := n.sharedBackends(ctx, exp.Namespace, host, members, exp)
	if err != nil {
		return err
	}
	// With a share of 0 there is nothing to route to exp.
	inGroup := slices.ContainsFunc(backends, func(b splitBackend) bool { return b.exp == exp })
	direct, rolling, err := n.reconcileHost(ctx, exp.Namespace, host, backends)
	if err != nil {
		return err
	}
	if inGroup && direct != nil && direct != exp {
		return configErrorWithReason(reasonSplitterNotReady, "no pod of the splitter %s for host %s is ready, "+
			"so only experiment %s gets traffic", splitterNameFor(host), host, direct.Name)
	}
	if inGroup && rolling && !routed(exp) {
		return configErrorWithReason(reasonSplitterNotReady, "the splitter %s for host %s is still rolling out "+
			"the split that includes this experiment", splitterNameFor(host), host)
	}
	return nil
}

// applyCanary applies exp's own canary Ingress. A host that no production
// Ingress serves is a configuration error: ingress-nginx ignores a canary that
// has nothing to merge with, so the experiment would read Running without ever
// getting a request. The canary is applied all the same, for "/" and without a
// class, so the split starts as soon as such an Ingress appears.
func (n *nginxRouter) applyCanary(ctx context.Context, exp *experimentalv1.Experiment,
	match *experimentalv1.TrafficMatch, weight int32) error {
	host := "localhost"
	if exp.Spec.Host != nil {
		host = *exp.Spec.Host
	}
	ingress, served, err := n.canaryIngress(ctx, exp.Namespace, host, serviceNameFor(exp),
		canaryAnnotations(match, weight))
	if err != nil {
		return err
	}
	ingress.Name = ingressNameFor(exp)
	ingress.Labels = ownedLabels(exp)
	if err := n.r.applyOwned(ctx, exp, ingress); err != nil {
		return fmt.Errorf("failed to apply Ingress: %w", err)
	}
	if !served {
		return noMatchingIngress(host)
	}
	logf.FromContext(ctx).Info("Canary Ingress reconciled", "ingress", ingress.Name, "weight", weight)
	return nil
}

func noMatchingIngress(host string) error {
	return configErrorWithReason(reasonNoMatchingIngress,
		"no production Ingress serves host %s, so ingress-nginx sends the experiment nothing", host)
}

// canaryIngress returns a canary Ingress, without a name or labels, that routes
// host to service with the class and paths of production's Ingress. It reports
// whether a production Ingress serves the host.
func (n *nginxRouter) canaryIngress(ctx context.Context, namespace, host, service string,
	annotations map[string]string) (*networkingv1.Ingress, bool, error) {
	prod, err := n.productionIngress(ctx, namespace, host)
	if err != nil {
		return nil, false, err
	}
	served := len(prod.paths) > 0
	if !served {
		prod.paths = []networkingv1.HTTPIngressPath{{Path: "/", PathType: new(networkingv1.PathTypePrefix)}}
	}
	if prod.legacyClass != "" {
		annotations[annotationIngressClass] = prod.legacyClass
	}
	backend := networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
		Name: service,
		Port: networkingv1.ServiceBackendPort{Number: experimentServicePort},
	}}
	paths := make([]networkingv1.HTTPIngressPath, len(prod.paths))
	for i, p := range prod.paths {
		paths[i] = networkingv1.HTTPIngressPath{Path: p.Path, PathType: p.PathType, Backend: backend}
	}
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Annotations: annotations},
		Spec: networkingv1.IngressSpec{
			IngressClassName: prod.class,
			Rules: []networkingv1.IngressRule{{
				Host: host,
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{Paths: paths},
				},
			}},
		},
	}, served, nil
}

// annotationIngressClass is the annotation that named an Ingress's class
// before spec.ingressClassName.
const annotationIngressClass = "kubernetes.io/ingress.class"

// ingressShape is what a canary Ingress takes from production's: its class
// and the paths of the host. serving are the Ingresses that serve it.
type ingressShape struct {
	serving     []client.Object
	class       *string
	legacyClass string
	paths       []networkingv1.HTTPIngressPath
}

// productionIngress returns the shape of the production Ingresses that serve
// host: those in namespace, else those in any namespace, since ingress-nginx
// merges a canary by host and not by namespace. The shape has no paths when no
// production Ingress serves the host. The lists go to the API server, because
// the cache holds only Expo's own Ingresses.
func (n *nginxRouter) productionIngress(ctx context.Context, namespace, host string) (ingressShape, error) {
	var shape ingressShape
	for _, scope := range []string{namespace, metav1.NamespaceAll} {
		list := &networkingv1.IngressList{}
		if err := n.r.reader().List(ctx, list, client.InNamespace(scope)); err != nil {
			return ingressShape{}, fmt.Errorf("failed to list Ingresses for host %s: %w", host, err)
		}
		if shape = shapeForHost(list.Items, host); len(shape.paths) > 0 {
			break
		}
	}
	return shape, nil
}

// shapeForHost returns the class and paths of the Ingresses that serve host.
// ingress-nginx weights only the paths that the canary and a production Ingress
// of the same class both list, so the canary copies them. Several Ingresses can
// share the host; the class is that of the first by name, and the paths are
// those of every one with that class.
func shapeForHost(ingresses []networkingv1.Ingress, host string) ingressShape {
	slices.SortFunc(ingresses, func(a, b networkingv1.Ingress) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Namespace, b.Namespace))
	})

	var shape ingressShape
	seen := map[string]bool{}
	for i := range ingresses {
		ing := &ingresses[i]
		if ing.Annotations[annotationCanary] == labelValueTrue {
			continue
		}
		legacy := ing.Annotations[annotationIngressClass]
		for _, rule := range ing.Spec.Rules {
			if rule.Host != host || rule.HTTP == nil {
				continue
			}
			shape.serving = append(shape.serving, ing)
			if len(shape.paths) == 0 {
				shape.class, shape.legacyClass = ing.Spec.IngressClassName, legacy
			} else if !equality.Semantic.DeepEqual(shape.class, ing.Spec.IngressClassName) || shape.legacyClass != legacy {
				continue
			}
			for _, p := range rule.HTTP.Paths {
				key := p.Path
				if p.PathType != nil {
					key += " " + string(*p.PathType)
				}
				if !seen[key] {
					seen[key] = true
					shape.paths = append(shape.paths, p)
				}
			}
		}
	}
	return shape
}

// CleanupSplit takes exp out of its host's routing. It deletes exp's canary
// Ingress, and on a shared host leaves the splitter to the experiments that
// remain. One that remains alone gets its own canary Ingress back, and with
// none left the splitter goes.
//
// The Ingress is owned and labelled, so it is looked up in the cache, and an
// experiment without one costs no API call.
func (n *nginxRouter) CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	if err := n.deleteCanary(ctx, exp); err != nil {
		return err
	}
	return n.leaveShared(ctx, exp, "")
}

// deleteCanary deletes exp's own canary Ingress. A missing Ingress is not an
// error.
func (n *nginxRouter) deleteCanary(ctx context.Context, exp *experimentalv1.Experiment) error {
	ingress := &networkingv1.Ingress{}
	key := types.NamespacedName{Name: ingressNameFor(exp), Namespace: exp.Namespace}
	if err := n.r.Get(ctx, key, ingress); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to read Ingress %s: %w", key.Name, err)
	}
	if !ownsObject(exp, ingress) {
		return nil
	}
	if err := n.r.Delete(ctx, ingress); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete Ingress %s: %w", key.Name, err)
	}
	// The cache may still show the Ingress when it is applied again, and the
	// apply must not be skipped then.
	n.r.applied.forget(client.ObjectKeyFromObject(exp))
	return nil
}

// canaryAnnotations returns the ingress-nginx annotations for a split
// experiment's canary Ingress. The header and cookie rules come from the
// experiment's match block and are checked before the weight, so requests that
// match them always reach the experiment; the rest follow trafficPercent.
func canaryAnnotations(match *experimentalv1.TrafficMatch, trafficPercent int32) map[string]string {
	annotations := map[string]string{
		annotationCanary:       labelValueTrue,
		annotationCanaryWeight: fmt.Sprintf("%d", trafficPercent),
	}
	if match == nil {
		return annotations
	}
	if h := match.Header; h != nil {
		annotations[annotationCanaryByHeader] = h.Name
		annotations[annotationCanaryHeaderValue] = h.Value
	}
	if match.Cookie != nil {
		annotations[annotationCanaryByCookie] = *match.Cookie
	}
	return annotations
}
