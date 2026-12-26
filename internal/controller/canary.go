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

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
// experiment is ready, and deletes it while none is.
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

	// Create canary Ingress
	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        ingressName,
			Namespace:   exp.Namespace,
			Annotations: canaryAnnotations(exp.Spec.Match, trafficPercent),
			Labels:      ownedLabels(exp),
		},
		Spec: networkingv1.IngressSpec{
			Rules: []networkingv1.IngressRule{
				{
					Host: host,
					IngressRuleValue: networkingv1.IngressRuleValue{
						HTTP: &networkingv1.HTTPIngressRuleValue{
							Paths: []networkingv1.HTTPIngressPath{
								{
									Path:     "/",
									PathType: &pathType,
									Backend: networkingv1.IngressBackend{
										Service: &networkingv1.IngressServiceBackend{
											Name: serviceName,
											Port: networkingv1.ServiceBackendPort{
												Number: 80,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	if err := n.r.applyOwned(ctx, exp, ingress); err != nil {
		return fmt.Errorf("failed to apply Ingress: %w", err)
	}

	log.Info("Canary Ingress reconciled", "ingress", ingressName, "weight", trafficPercent)
	return nil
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
