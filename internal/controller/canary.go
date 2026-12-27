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

// ReconcileSplit applies the canary Ingress for exp's host once a pod of the
// experiment is ready, and deletes it while none is. A host that no production
// Ingress serves is a configuration error: ingress-nginx ignores a canary that
// has nothing to merge with, so the experiment would read Running without ever
// getting a request. The canary is applied all the same, for "/" and without a
// class, so the split starts as soon as such an Ingress appears.
func (n *nginxRouter) ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
	log := logf.FromContext(ctx)

	if !n.r.podsServe(ctx, exp) {
		if err := n.CleanupSplit(ctx, exp); err != nil {
			return err
		}
		return workloadNotReady(exp)
	}

	serviceName := serviceNameFor(exp)
	ingressName := ingressNameFor(exp)
	host := "localhost"
	if exp.Spec.Host != nil {
		host = *exp.Spec.Host
	}
	trafficPercent := experimentalv1.DefaultTrafficPercent
	if exp.Spec.TrafficPercent != nil {
		trafficPercent = *exp.Spec.TrafficPercent
	}

	backend := networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
		Name: serviceName,
		Port: networkingv1.ServiceBackendPort{Number: experimentServicePort},
	}}
	prod, err := n.productionIngress(ctx, exp.Namespace, host)
	if err != nil {
		return err
	}
	served := len(prod.paths) > 0
	if !served {
		prod.paths = []networkingv1.HTTPIngressPath{{Path: "/", PathType: new(networkingv1.PathTypePrefix)}}
	}
	annotations := canaryAnnotations(exp.Spec.Match, trafficPercent)
	if prod.legacyClass != "" {
		annotations[annotationIngressClass] = prod.legacyClass
	}
	paths := make([]networkingv1.HTTPIngressPath, len(prod.paths))
	for i, p := range prod.paths {
		paths[i] = networkingv1.HTTPIngressPath{Path: p.Path, PathType: p.PathType, Backend: backend}
	}

	// Create canary Ingress
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        ingressName,
			Namespace:   exp.Namespace,
			Annotations: annotations,
			Labels:      ownedLabels(exp),
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: prod.class,
			Rules: []networkingv1.IngressRule{{
				Host: host,
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{Paths: paths},
				},
			}},
		},
	}

	if err := n.r.applyOwned(ctx, exp, ingress); err != nil {
		return fmt.Errorf("failed to apply Ingress: %w", err)
	}
	if !served {
		return configErrorWithReason(reasonNoMatchingIngress,
			"no production Ingress serves host %s, so ingress-nginx sends the experiment nothing", host)
	}

	log.Info("Canary Ingress reconciled", "ingress", ingressName, "weight", trafficPercent)
	return nil
}

// annotationIngressClass is the annotation that named an Ingress's class
// before spec.ingressClassName.
const annotationIngressClass = "kubernetes.io/ingress.class"

// ingressShape is what a canary Ingress takes from production's: its class
// and the paths of the host.
type ingressShape struct {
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

// CleanupSplit deletes the canary Ingress. The Ingress is owned and labelled,
// so it is read from the cache first, and an experiment without one costs no
// API call. A missing Ingress is not an error.
func (n *nginxRouter) CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error {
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
