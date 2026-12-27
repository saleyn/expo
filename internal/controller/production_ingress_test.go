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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// productionIngressFor returns a production Ingress that serves path of host.
func productionIngressFor(namespace, host, path string) *networkingv1.Ingress {
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "prod-" + strings.ReplaceAll(host, ".", "-"), Namespace: namespace},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			Host: host,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{
					Path: path, PathType: new(networkingv1.PathTypePrefix),
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
						Name: "prod-web", Port: networkingv1.ServiceBackendPort{Number: 80}}},
				}},
			}},
		}}},
	}
}

// createProductionIngress gives an envtest spec the production Ingress that the
// nginx backend splits.
func createProductionIngress(ctx context.Context, host string) {
	GinkgoHelper()
	ing := productionIngressFor(testNamespace, host, "/")
	Expect(k8sClient.Create(ctx, ing)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, ing))).To(Succeed())
	})
}

func trafficCondition(exp *experimentalv1.Experiment) metav1.Condition {
	if c := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// TestHostWithoutProductionIngress checks that an experiment whose host no
// production Ingress serves says so instead of claiming a share of traffic, and
// that it recovers once the Ingress exists.
func TestHostWithoutProductionIngress(t *testing.T) {
	exp := splitExperiment("experiment-dyn-typo", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, readyWorkload(exp),
		productionIngressFor(testNamespace, "other.example.com", "/"))

	res, got := f.passOf(exp.Name)
	if res.RequeueAfter != ingressRecheckInterval {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, ingressRecheckInterval)
	}
	if got.Status.Phase != experimentalv1.PhaseFailed || !strings.Contains(got.Status.Message, statusHost) {
		t.Errorf("phase %s, message %q; want Failed with the host", got.Status.Phase, got.Status.Message)
	}
	if c := trafficCondition(got); c.Status != metav1.ConditionFalse || c.Reason != reasonNoMatchingIngress {
		t.Errorf("TrafficRouted = %s/%s, want False/%s", c.Status, c.Reason, reasonNoMatchingIngress)
	}
	if meta.IsStatusConditionTrue(got.Status.Conditions, experimentalv1.ConditionReady) {
		t.Error("Ready is True without any traffic")
	}
	if s := got.Status.TrafficServing; s != "" && s != "0%" {
		t.Errorf("trafficServing = %q, want none", s)
	}

	prod := productionIngressFor(testNamespace, statusHost, "/")
	if err := f.c.Create(context.Background(), prod); err != nil {
		t.Fatal(err)
	}
	f.passOf(exp.Name)
	got = f.stored()
	if got.Status.Phase != experimentalv1.PhaseRunning || got.Status.TrafficServing != servingTenPercent || got.Status.Message != "" {
		t.Errorf("phase %s, serving %s, message %q; want Running with 10%%",
			got.Status.Phase, got.Status.TrafficServing, got.Status.Message)
	}

	if err := f.c.Delete(context.Background(), prod); err != nil {
		t.Fatal(err)
	}
	f.passOf(exp.Name)
	if got = f.stored(); got.Status.TrafficServing != "0%" {
		t.Errorf("trafficServing = %q after the Ingress went, want 0%%", got.Status.TrafficServing)
	}
}

// TestProductionIngressInAnotherNamespace checks that the canary copies the
// paths of an Ingress elsewhere only when its own namespace has none.
func TestProductionIngressInAnotherNamespace(t *testing.T) {
	for _, tc := range []struct {
		name string
		objs []client.Object
		want string
	}{
		{"elsewhere only", []client.Object{productionIngressFor("shared", statusHost, "/shared")}, "/shared"},
		{"both", []client.Object{productionIngressFor("shared", statusHost, "/shared"),
			productionIngressFor(testNamespace, statusHost, "/own")}, "/own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-elsewhere", statusHost, 10)
			f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, append(tc.objs, readyWorkload(exp))...)
			if err := f.pass(); err != nil {
				t.Fatal(err)
			}
			got := &networkingv1.Ingress{}
			if !f.exists(got, ingressNameFor(exp)) {
				t.Fatal("no canary Ingress")
			}
			if paths := got.Spec.Rules[0].HTTP.Paths; len(paths) != 1 || paths[0].Path != tc.want {
				t.Errorf("canary paths = %v, want %s", paths, tc.want)
			}
			if phase := f.stored().Status.Phase; phase != experimentalv1.PhaseRunning {
				t.Errorf("phase = %s, want Running", phase)
			}
		})
	}
}
