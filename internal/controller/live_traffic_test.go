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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	thisCluster = "this-cluster"
	appImage    = "registry.example.com/app:branch"
)

// failIngressDelete returns hooks that fail the delete of an Ingress, which is
// how the nginx router removes a split, while *on is true.
func failIngressDelete(on *bool) interceptor.Funcs {
	return interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*networkingv1.Ingress); ok && *on {
				return errAPI
			}
			return c.Delete(ctx, obj, opts...)
		},
	}
}

func TestDisableKeepsPodsWhileTheyAreRouted(t *testing.T) {
	exp := splitExperiment("experiment-dyn-drain", statusHost, 10)
	fail := false
	f := newSafetyFixture(t, TrafficBackendNginx, exp, failIngressDelete(&fail), readyWorkload(exp))
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	f.update(func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) })

	fail = true
	if err := f.pass(); !errors.Is(err, errAPI) {
		t.Fatalf("pass = %v, want the routing error", err)
	}
	if !f.exists(&appsv1.Deployment{}, exp.Name) {
		t.Error("the pods were deleted while the canary still routes to them")
	}
	fail = false
	if err := f.pass(); err != nil {
		t.Fatal(err)
	}
	if f.exists(&appsv1.Deployment{}, exp.Name) || f.exists(&networkingv1.Ingress{}, ingressNameFor(exp)) {
		t.Error("the disabled experiment left its workload or canary")
	}
}

func TestWorkloadTypeChangeWithdrawsRoutingFirst(t *testing.T) {
	for _, to := range []experimentalv1.WorkloadType{
		experimentalv1.WorkloadTypeStatefulSet, experimentalv1.WorkloadTypeDeployment,
	} {
		exp := splitExperiment("experiment-dyn-retype", statusHost, 10)
		var old client.Object = &appsv1.Deployment{}
		if to == experimentalv1.WorkloadTypeDeployment {
			exp.Spec.WorkloadType = experimentalv1.WorkloadTypeStatefulSet
			old = &appsv1.StatefulSet{}
		}
		fail := false
		f := newSafetyFixture(t, TrafficBackendNginx, exp, failIngressDelete(&fail), readyWorkload(exp))
		if err := f.pass(); err != nil {
			t.Fatal(err)
		}
		f.update(func(e *experimentalv1.Experiment) { e.Spec.WorkloadType = to })
		fail = true
		if err := f.pass(); !errors.Is(err, errAPI) {
			t.Errorf("to %s: pass = %v, want the routing error", to, err)
		}
		if !f.exists(old, exp.Name) {
			t.Errorf("to %s: the old workload was deleted while it is routed to", to)
		}
	}
}

func TestReplacingAForeignOrUnreadableWorkload(t *testing.T) {
	exp := splitExperiment("experiment-dyn-foreign-type", statusHost, 10)
	foreign := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: exp.Name, Namespace: exp.Namespace}}
	r := &ExperimentReconciler{Client: failureClient(t, interceptor.Funcs{}, foreign), Router: &recordingRouter{err: errAPI}}
	if err := r.withdrawBeforeReplacing(context.Background(), exp, &appsv1.StatefulSet{}); err != nil {
		t.Errorf("foreign workload: %v, want it ignored", err)
	}
	r.Client = failureClient(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errAPI
		},
	})
	for _, w := range []experimentalv1.WorkloadType{
		experimentalv1.WorkloadTypeDeployment, experimentalv1.WorkloadTypeStatefulSet,
	} {
		exp.Spec.WorkloadType = w
		if err := r.reconcileWorkload(context.Background(), exp, nil); !errors.Is(err, errAPI) {
			t.Errorf("%s with an unreadable workload: %v, want %v", w, err, errAPI)
		}
	}
}

// TestHostHolderMustBeAbleToServe checks which older experiments keep a newer
// one off their host.
func TestHostHolderMustBeAbleToServe(t *testing.T) {
	t.Setenv("CLUSTER_NAME", thisCluster)
	for _, tc := range []struct {
		name     string
		mutate   func(*experimentalv1.Experiment)
		conflict bool
	}{
		{"valid", func(*experimentalv1.Experiment) {}, true},
		{"targets this cluster", func(e *experimentalv1.Experiment) { e.Spec.TargetClusters = []string{thisCluster} }, true},
		{"targets another cluster", func(e *experimentalv1.Experiment) { e.Spec.TargetClusters = []string{"elsewhere"} }, false},
		{"spec error", func(e *experimentalv1.Experiment) { e.Spec.TTL = new("7days") }, false},
	} {
		older := splitExperiment("experiment-dyn-older", statusHost, 20)
		older.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
		tc.mutate(older)
		exp := splitExperiment("experiment-dyn-newer", statusHost, 10)
		exp.CreationTimestamp = metav1.Now()
		f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, older, readyWorkload(older), readyWorkload(exp))
		f.passOf(older.Name)
		_, got := f.passOf(exp.Name)
		if conflict := got.Status.Phase == experimentalv1.PhaseFailed; conflict != tc.conflict {
			t.Errorf("%s: conflict = %v (%s), want %v", tc.name, conflict, got.Status.Message, tc.conflict)
		}
	}
}

func TestHostCheckReturnsClusterNameError(t *testing.T) {
	older := splitExperiment("experiment-dyn-older", statusHost, 20)
	older.Spec.TargetClusters = []string{thisCluster}
	exp := splitExperiment("experiment-dyn-newer", statusHost, 10)
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == clusterInfoConfigMap {
				return errAPI
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}, older)
	if _, _, err := f.r.checkCanaryConflict(context.Background(), exp); !errors.Is(err, errAPI) {
		t.Errorf("checkCanaryConflict = %v, want %v", err, errAPI)
	}
}

func TestHostClaimChanged(t *testing.T) {
	exp := func(generation int64, ttl string) *experimentalv1.Experiment {
		e := splitExperiment("experiment-dyn-claim", statusHost, 10)
		e.Generation, e.Status.ObservedGeneration = generation, generation
		status := metav1.ConditionTrue
		if ttl != "" {
			status = metav1.ConditionFalse
		}
		setCondition(&e.Status, experimentalv1.ConditionSpecValid, status, "Test", "")
		return e
	}
	for _, tc := range []struct {
		name          string
		before, after client.Object
		want          bool
	}{
		{"new spec", exp(1, ""), exp(2, ""), true},
		{"spec found invalid", exp(1, ""), exp(1, "bad"), true},
		{"other status change", exp(1, ""), exp(1, ""), false},
		{"other kind", &corev1.Pod{}, &corev1.Pod{}, false},
	} {
		if got := hostClaimChanged.Update(event.UpdateEvent{ObjectOld: tc.before, ObjectNew: tc.after}); got != tc.want {
			t.Errorf("%s: hostClaimChanged = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestObservedGenerationFollowsEveryPass(t *testing.T) {
	exp := splitExperiment("experiment-dyn-observed", statusHost, 10)
	exp.Generation = 1
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	for generation, mutate := range []func(*experimentalv1.Experiment){
		func(*experimentalv1.Experiment) {},
		func(e *experimentalv1.Experiment) { e.Spec.TTL = new("7days") },
		func(e *experimentalv1.Experiment) { e.Spec.Enabled = new(false) },
		func(e *experimentalv1.Experiment) { e.Spec.TTL = nil }, // Already disabled.
	} {
		want := int64(generation) + 1
		f.update(func(e *experimentalv1.Experiment) {
			e.Generation = want
			mutate(e)
		})
		if _, got := f.passOf(exp.Name); got.Status.ObservedGeneration != want {
			t.Errorf("observedGeneration = %d in phase %s, want %d", got.Status.ObservedGeneration, got.Status.Phase, want)
		}
	}
}

// baselineWithSidecar returns a baseline pod whose sidecar comes first, as with
// Istio's holdApplicationUntilProxyStarts.
func baselineWithSidecar(selector map[string]string) *corev1.Pod {
	pod := newBaselinePod("mesh-0", selector)
	pod.Annotations = map[string]string{defaultContainerAnnotation: testAppName}
	pod.Spec.Containers = []corev1.Container{
		{Name: "istio-proxy", Image: "istio/proxyv2:1", Ports: []corev1.ContainerPort{{ContainerPort: 15090}}},
		{Name: testAppName, Image: "registry.example.com/app:live", Ports: []corev1.ContainerPort{{ContainerPort: 3000}}},
	}
	pod.Spec.Volumes = []corev1.Volume{{Name: configVolumeName,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	return pod
}

func TestExperimentRunsInTheApplicationContainer(t *testing.T) {
	selector := map[string]string{testLabelKey: "mesh"}
	exp := splitExperiment("experiment-dyn-mesh", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	exp.Spec.BaselineSelector = selector
	exp.Spec.Image = new(appImage)
	exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, readyWorkload(exp))
	template, err := f.r.podTemplate(context.Background(), exp, []corev1.Pod{*baselineWithSidecar(selector)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.podTemplate(context.Background(), exp, nil); err == nil {
		t.Error("podTemplate without a baseline pod succeeded")
	}
	proxy, app := template.Spec.Containers[0], template.Spec.Containers[1]
	if proxy.Image != "istio/proxyv2:1" || len(proxy.VolumeMounts) != 0 {
		t.Errorf("sidecar = %+v, want it unchanged", proxy)
	}
	if app.Image != appImage || len(app.VolumeMounts) != 1 || app.VolumeMounts[0].MountPath != configMountPath {
		t.Errorf("application container = %+v, want the experiment image and config", app)
	}

	names := map[string]bool{}
	for _, v := range template.Spec.Volumes {
		if names[v.Name] {
			t.Errorf("two volumes are named %s", v.Name)
		}
		names[v.Name] = true
	}
	if len(names) != 2 || !names[app.VolumeMounts[0].Name] {
		t.Errorf("volumes = %v, want the baseline's and the mounted ConfigMap", names)
	}

	dep := readyWorkload(exp).(*appsv1.Deployment)
	dep.Spec.Template = template
	g := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, dep)
	if port := g.r.servicePort(context.Background(), exp); port != 3000 {
		t.Errorf("servicePort = %d, want the application's 3000", port)
	}
}

func TestMainContainer(t *testing.T) {
	containers := []corev1.Container{{Name: "proxy"}, {Name: testAppName}}
	for name, want := range map[string]int{"": 0, testAppName: 1, "gone": 0} {
		if got := mainContainer(map[string]string{defaultContainerAnnotation: name}, containers); got != want {
			t.Errorf("mainContainer(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestConfigNeedsAFreeMountPath(t *testing.T) {
	selector := map[string]string{testLabelKey: "mounts"}
	exp := splitExperiment("experiment-dyn-mounts", statusHost, 10)
	exp.Spec.Traffic = experimentalv1.TrafficModeNone
	exp.Spec.BaselineSelector = selector
	exp.Spec.Config = map[string]string{testConfigKey: testConfigValue}
	pod := baselineWithSidecar(selector)
	pod.Spec.Containers[1].VolumeMounts = []corev1.VolumeMount{{Name: configVolumeName, MountPath: "/etc/config/"}}
	f := newSafetyFixture(t, TrafficBackendGateway, exp, interceptor.Funcs{}, pod)
	res, got := f.passOf(exp.Name)
	if !strings.Contains(got.Status.Message, configMountPath) || res.RequeueAfter != baselineRecheckInterval {
		t.Errorf("message %q, RequeueAfter %v; want a spec error that is checked again", got.Status.Message, res.RequeueAfter)
	}
	pod.Spec.Containers[1].VolumeMounts[0].MountPath = "/etc/config-other"
	for _, p := range []*corev1.Pod{{}, pod} {
		if volume := volumeAtConfigPath(p); volume != "" {
			t.Errorf("volumeAtConfigPath = %q, want none at %s", volume, configMountPath)
		}
	}
}

// TestUserRolesNameTheAPIGroup checks that the roles meant for users grant
// access to the group that the CRD defines.
func TestUserRolesNameTheAPIGroup(t *testing.T) {
	for _, pattern := range []string{"config/rbac/experiment_*_role.yaml", "dist/chart/templates/rbac/experiment-*-role.yaml"} {
		files, err := filepath.Glob(filepath.Join("..", "..", pattern))
		if err != nil || len(files) != 3 {
			t.Fatalf("%s: files %v, error %v; want 3 files", pattern, files, err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(data), "- "+experimentalv1.SchemeGroupVersion.Group+"\n"); n != 2 {
				t.Errorf("%s names the group %s %d times, want 2", file, experimentalv1.SchemeGroupVersion.Group, n)
			}
		}
	}
}
