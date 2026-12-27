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
	"errors"
	"maps"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

func TestOwnsObject(t *testing.T) {
	exp := splitExperiment("experiment-dyn-owner", statusHost, 10)
	exp.UID = "this"
	other := splitExperiment("experiment-dyn-other", statusHost, 10)
	owned := func(uid types.UID, labels map[string]string) *corev1.ConfigMap {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Labels: labels}}
		if uid != "" {
			cm.OwnerReferences = []metav1.OwnerReference{{Controller: new(true), UID: uid}}
		}
		return cm
	}
	for _, tc := range []struct {
		name string
		obj  *corev1.ConfigMap
		want bool
	}{
		{"controlled by the experiment", owned("this", nil), true},
		{"controlled by something else", owned("that", ownedLabels(exp)), false},
		{"orphan with the experiment's labels", owned("", ownedLabels(exp)), true},
		{"orphan of another experiment", owned("", ownedLabels(other)), false},
		{"unrelated", owned("", nil), false},
	} {
		if got := ownsObject(exp, tc.obj); got != tc.want {
			t.Errorf("%s: ownsObject = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// foreignData is the content of a ConfigMap that something else created.
func foreignData() map[string]string { return map[string]string{"owner": "someone else"} }

// foreignObjects returns objects that something else created under the names
// the experiment would use.
func foreignObjects(exp *experimentalv1.Experiment) []client.Object {
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: exp.Namespace}
	}
	return []client.Object{
		&appsv1.Deployment{ObjectMeta: meta(exp.Name)},
		&appsv1.StatefulSet{ObjectMeta: meta(exp.Name)},
		&corev1.ConfigMap{ObjectMeta: meta(configMapNameFor(exp)), Data: foreignData()},
		&corev1.Service{ObjectMeta: meta(serviceNameFor(exp))},
		&corev1.Service{ObjectMeta: meta(headlessNameFor(exp))},
		&networkingv1.Ingress{ObjectMeta: meta(ingressNameFor(exp))},
	}
}

func TestDisableKeepsForeignObjects(t *testing.T) {
	exp := splitExperiment("experiment-dyn-foreign", statusHost, 10)
	exp.Spec.Enabled = new(false)
	foreign := foreignObjects(exp)
	f := newSafetyFixture(t, TrafficBackendNginx, exp, interceptor.Funcs{}, foreign...)
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	for _, obj := range foreign {
		if !f.exists(obj, obj.GetName()) {
			t.Errorf("%T %s was deleted", obj, obj.GetName())
		}
	}
}

func TestApplyRefusesForeignObject(t *testing.T) {
	exp := splitExperiment("experiment-dyn-taken", statusHost, 10)
	exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: configMapNameFor(exp), Namespace: exp.Namespace},
		Data: foreignData()}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, cm)

	if err := f.pass(); err == nil || !strings.Contains(err.Error(), "does not belong to this experiment") {
		t.Fatalf("pass = %v, want an ownership error", err)
	}
	if !f.exists(cm, cm.Name) || !maps.Equal(cm.Data, foreignData()) || len(cm.OwnerReferences) != 0 {
		t.Errorf("ConfigMap = %+v, want it untouched", cm)
	}
}

func TestOwnershipReadErrorIsReturned(t *testing.T) {
	exp := splitExperiment("experiment-dyn-unread", statusHost, 10)
	r := &ExperimentReconciler{Client: failureClient(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errAPI
		},
	})}
	if err := r.checkOwnership(context.Background(), exp, &corev1.Service{}); !errors.Is(err, errAPI) {
		t.Errorf("checkOwnership = %v, want %v", err, errAPI)
	}
}

func TestWorkloadTypeChangeReplacesTheWorkload(t *testing.T) {
	exp := splitExperiment("experiment-dyn-switch", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	check := func(step string, deployment, statefulSet bool) {
		t.Helper()
		if err := f.pass(); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got := f.exists(&appsv1.Deployment{}, exp.Name); got != deployment {
			t.Errorf("%s: Deployment exists = %v", step, got)
		}
		if got := f.exists(&appsv1.StatefulSet{}, exp.Name); got != statefulSet {
			t.Errorf("%s: StatefulSet exists = %v", step, got)
		}
		headless := &corev1.Service{}
		if got := f.exists(headless, headlessNameFor(exp)); got != statefulSet {
			t.Errorf("%s: headless Service exists = %v", step, got)
		} else if got && (headless.Spec.ClusterIP != corev1.ClusterIPNone || !headless.Spec.PublishNotReadyAddresses) {
			t.Errorf("%s: headless Service spec = %+v", step, headless.Spec)
		}
	}
	setType := func(w experimentalv1.WorkloadType) func(*experimentalv1.Experiment) {
		return func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = w }
	}

	check("Deployment", true, false)
	f.update(setType(experimentalv1.WorkloadTypeStatefulSet))
	check("to StatefulSet", false, true)
	f.update(setType(experimentalv1.WorkloadTypeDeployment))
	check("back to Deployment", true, false)
	f.update(func(e *experimentalv1.Experiment) {
		e.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet
		e.Spec.Enabled = new(false)
	})
	check("switched and disabled at once", false, false)
}

func TestRemovedConfigDeletesTheConfigMap(t *testing.T) {
	exp := splitExperiment("experiment-dyn-config", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{})
	for _, want := range []bool{true, false} {
		if err := f.pass(); err != nil {
			t.Fatal(err)
		}
		if got := f.exists(&corev1.ConfigMap{}, configMapNameFor(exp)); got != want {
			t.Errorf("ConfigMap exists = %v, want %v", got, want)
		}
		f.update(func(e *experimentalv1.Experiment) { e.Spec.Config = nil })
	}
}

// TestReplacedObjectDeleteErrors checks that a pass which cannot remove an
// object the spec no longer names is retried.
func TestReplacedObjectDeleteErrors(t *testing.T) {
	dep, sts := experimentalv1.WorkloadTypeDeployment, experimentalv1.WorkloadTypeStatefulSet
	for _, tc := range []struct {
		name     string
		from, to experimentalv1.WorkloadType
		failing  func(client.Object) bool
	}{
		{"Deployment", dep, sts, func(o client.Object) bool { _, ok := o.(*appsv1.Deployment); return ok }},
		{"StatefulSet", sts, dep, func(o client.Object) bool { _, ok := o.(*appsv1.StatefulSet); return ok }},
		{"headless Service", sts, dep, func(o client.Object) bool { _, ok := o.(*corev1.Service); return ok }},
		{"ConfigMap", dep, dep, func(o client.Object) bool { _, ok := o.(*corev1.ConfigMap); return ok }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := splitExperiment("experiment-dyn-replace", statusHost, 10)
			exp.Spec.Traffic = experimentalv1.TrafficModeNone
			exp.Spec.WorkloadType = tc.from
			exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
			f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if tc.failing(obj) {
						return errAPI
					}
					return c.Delete(ctx, obj, opts...)
				},
			})
			if err := f.pass(); err != nil {
				t.Fatal(err)
			}
			f.update(func(e *experimentalv1.Experiment) {
				e.Spec.WorkloadType = tc.to
				e.Spec.Config = nil
			})
			if err := f.pass(); !errors.Is(err, errAPI) {
				t.Errorf("pass = %v, want %v", err, errAPI)
			}
		})
	}
}

func TestServicePort(t *testing.T) {
	port := func(name string, number int32, proto corev1.Protocol) corev1.ContainerPort {
		return corev1.ContainerPort{Name: name, ContainerPort: number, Protocol: proto}
	}
	for _, tc := range []struct {
		name  string
		ports []corev1.ContainerPort
		want  int32
	}{
		{"none declared", nil, defaultContainerPort},
		{"named http", []corev1.ContainerPort{port("metrics", 9090, ""), port(httpPortName, 3000, "")}, 3000},
		{"first TCP", []corev1.ContainerPort{port("dns", 53, corev1.ProtocolUDP),
			port("web", 5000, corev1.ProtocolTCP), port("metrics", 9090, "")}, 5000},
		{"UDP only", []corev1.ContainerPort{port("dns", 53, corev1.ProtocolUDP)}, defaultContainerPort},
	} {
		exp := splitExperiment("experiment-dyn-port", statusHost, 10)
		dep := readyWorkload(exp).(*appsv1.Deployment)
		dep.Spec.Template.Spec.Containers = []corev1.Container{{Name: testAppName, Ports: tc.ports}}
		f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, dep)
		if got := f.r.servicePort(context.Background(), exp); got != tc.want {
			t.Errorf("%s: servicePort = %d, want %d", tc.name, got, tc.want)
		}
	}
}
