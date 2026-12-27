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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// readyWorkload returns exp's Deployment or StatefulSet reporting one ready,
// current pod, as its controller would. A split is written only for an
// experiment with a ready pod, so fixtures that expect the split include it.
// Fake clients that hold it need its kind as a status subresource, so the
// reconciler's apply keeps the status.
func readyWorkload(exp *experimentalv1.Experiment) client.Object {
	meta := metav1.ObjectMeta{Name: exp.Name, Namespace: exp.Namespace, Generation: 1,
		Labels: ownedLabels(exp)}
	if exp.Spec.WorkloadType == experimentalv1.WorkloadTypeStatefulSet {
		return &appsv1.StatefulSet{ObjectMeta: meta, Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1,
			CurrentRevision: "r1", UpdateRevision: "r1"}}
	}
	return &appsv1.Deployment{ObjectMeta: meta, Status: appsv1.DeploymentStatus{
		ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}}
}

// podsAlwaysReady stands in for the ready-pod check in router tests that run
// no workload.
func podsAlwaysReady(context.Context, *experimentalv1.Experiment) bool { return true }

// withReadyWorkloads returns objs with a ready workload for each Experiment
// among them.
func withReadyWorkloads(objs []client.Object) []client.Object {
	out := objs
	for _, obj := range objs {
		if exp, ok := obj.(*experimentalv1.Experiment); ok {
			out = append(out, readyWorkload(exp))
		}
	}
	return out
}

// workloadStatusKinds are the workload kinds that fake clients treat as
// having a status subresource.
func workloadStatusKinds() []client.Object {
	return []client.Object{&appsv1.Deployment{}, &appsv1.StatefulSet{}}
}

// markWorkloadReady reports one ready pod for the Deployment or StatefulSet
// that the manager under test creates for key, as its controller would.
// envtest runs no workload controllers, so without it a split experiment
// waits for a ready pod forever.
func markWorkloadReady(ctx context.Context, c client.Client, key client.ObjectKey) {
	GinkgoHelper()
	Eventually(func() error {
		dep := &appsv1.Deployment{}
		if err := c.Get(ctx, key, dep); err == nil {
			dep.Status = appsv1.DeploymentStatus{ObservedGeneration: dep.Generation,
				Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}
			return c.Status().Update(ctx, dep)
		}
		sts := &appsv1.StatefulSet{}
		if err := c.Get(ctx, key, sts); err != nil {
			return err
		}
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation,
			Replicas: 1, ReadyReplicas: 1, CurrentRevision: "r1", UpdateRevision: "r1"}
		return c.Status().Update(ctx, sts)
	}, 20*time.Second, 100*time.Millisecond).Should(Succeed())
}
