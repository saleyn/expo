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
	"maps"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// serviceAccountVolumePrefix names the projected token volume that the
// ServiceAccount admission plugin injects into every pod.
const serviceAccountVolumePrefix = "kube-api-access-"

// baselineLabelSelector returns the selector for an Experiment's baseline pods.
// It excludes pods with the experiment label: in all mode, experiment pods carry
// the baseline labels too, and must not be picked as their own baseline.
func baselineLabelSelector(exp *experimentalv1.Experiment) (labels.Selector, error) {
	selector := labels.SelectorFromSet(labels.Set(exp.Spec.BaselineSelector))
	notExperiment, err := labels.NewRequirement(experimentLabelKey, selection.DoesNotExist, nil)
	if err != nil {
		return nil, err
	}
	return selector.Add(*notExperiment), nil
}

// countBaselinePods counts the baseline pods, reading only their metadata.
func (r *ExperimentReconciler) countBaselinePods(ctx context.Context, exp *experimentalv1.Experiment) (int, error) {
	selector, err := baselineLabelSelector(exp)
	if err != nil {
		return 0, err
	}
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("PodList"))
	if err := r.reader().List(ctx, list, client.InNamespace(exp.Namespace), client.MatchingLabelsSelector{Selector: selector}); err != nil {
		return 0, fmt.Errorf("failed to count baseline pods: %w", err)
	}
	return len(list.Items), nil
}

// sanitizeBaselinePodSpec clears the fields Kubernetes fills in on a running pod
// that must not be copied into a pod template: the node it was scheduled to (which
// would pin every experiment pod to that node), the priority computed from its
// priority class, the hostname and subdomain of a StatefulSet's pod, ephemeral
// containers, and the injected ServiceAccount token
// volume with its mounts (admission injects a fresh one into each new pod).
func sanitizeBaselinePodSpec(spec *corev1.PodSpec) {
	spec.NodeName = ""
	spec.Priority = nil
	spec.Hostname = ""
	spec.Subdomain = ""
	spec.EphemeralContainers = nil

	injected := map[string]bool{}
	var volumes []corev1.Volume
	for _, v := range spec.Volumes {
		if strings.HasPrefix(v.Name, serviceAccountVolumePrefix) && v.Projected != nil {
			injected[v.Name] = true
			continue
		}
		volumes = append(volumes, v)
	}
	spec.Volumes = volumes
	if len(injected) == 0 {
		return
	}

	strip := func(containers []corev1.Container) {
		for i := range containers {
			var mounts []corev1.VolumeMount
			for _, m := range containers[i].VolumeMounts {
				if !injected[m.Name] {
					mounts = append(mounts, m)
				}
			}
			containers[i].VolumeMounts = mounts
		}
	}
	strip(spec.InitContainers)
	strip(spec.Containers)
}

// writableClaims returns the names of the persistent volume claims that spec
// mounts for writing. An experiment copied from a pod with such a claim would
// write to production's data. A generic ephemeral volume is not listed: each
// pod gets its own claim for it.
func writableClaims(spec *corev1.PodSpec) []string {
	var claims []string
	for _, v := range spec.Volumes {
		if c := v.PersistentVolumeClaim; c != nil && !c.ReadOnly {
			claims = append(claims, c.ClaimName)
		}
	}
	return claims
}

// defaultContainerAnnotation names a pod's application container. kubectl reads
// it, and Istio's injector sets it.
const defaultContainerAnnotation = "kubectl.kubernetes.io/default-container"

// mainContainer returns the index of the container that runs the application:
// the one that the pod's default-container annotation names, else the first. An
// injected sidecar can come first, such as an istio-proxy that must start
// before the application, so the position alone is not enough. The containers
// are not reordered, since their order is their start order.
func mainContainer(annotations map[string]string, containers []corev1.Container) int {
	if name := annotations[defaultContainerAnnotation]; name != "" {
		i := slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == name })
		if i >= 0 {
			return i
		}
	}
	return 0
}

const (
	// configVolumeName is the volume of the experiment's ConfigMap.
	configVolumeName = "config"
	// configMountPath is where the main container finds spec.config.
	configMountPath = "/etc/config"
)

// mountConfig mounts the ConfigMap into the container at index main. A copied
// baseline may have a volume of the same name already, and names must be unique
// in a pod, so the name is prefixed until it is free.
func mountConfig(spec *corev1.PodSpec, main int, configMap string) {
	name := configVolumeName
	for slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == name }) {
		name = "expo-" + name
	}
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{
		ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: configMap}}}})
	c := &spec.Containers[main]
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: name, MountPath: configMountPath})
}

// volumeAtConfigPath returns the volume that pod's main container mounts at
// configMountPath, or "". Two volumes cannot share a path, and replacing the
// baseline's would silently take files from the application.
func volumeAtConfigPath(pod *corev1.Pod) string {
	if len(pod.Spec.Containers) == 0 {
		return ""
	}
	for _, m := range pod.Spec.Containers[mainContainer(pod.Annotations, pod.Spec.Containers)].VolumeMounts {
		if path.Clean(m.MountPath) == configMountPath {
			return m.Name
		}
	}
	return ""
}

// dropServiceAccount makes a copied baseline pod spec run under the
// namespace's default service account with no token mounted, so experiment
// pods do not carry the production workload's API credentials.
func dropServiceAccount(spec *corev1.PodSpec) {
	spec.ServiceAccountName = ""
	spec.DeprecatedServiceAccount = ""
	spec.AutomountServiceAccountToken = new(false)
}

// podTemplateLabels returns the labels for experiment pods. In all mode they
// also carry the baseline labels, so Services that select production pods by
// those labels route to the experiment pods too. A baseline label overrides one
// of the controller's own labels, except the experiment and experiment-name
// labels, which the controller's selectors and cache depend on, and the
// managed-by label, which marks the pods as Expo's.
func podTemplateLabels(exp *experimentalv1.Experiment, base map[string]string) map[string]string {
	out := maps.Clone(base)
	if exp.Spec.Traffic != experimentalv1.TrafficModeAll {
		return out
	}
	for key, value := range exp.Spec.BaselineSelector {
		if key == experimentLabelKey || key == experimentNameLabelKey || key == labelManagedBy {
			continue
		}
		out[key] = value
	}
	return out
}

// ownedLabels returns the labels on every object the controller creates for an
// experiment. The managed-by label lets GitOps tools such as Argo CD leave
// these objects out of their sync scope. Selectors use only the experiment-name
// label, so adding labels here never changes an immutable selector.
func ownedLabels(exp *experimentalv1.Experiment) map[string]string {
	return map[string]string{
		labelAppName:           labelValueExperiment,
		labelManagedBy:         labelValueExpo,
		experimentLabelKey:     labelValueTrue,
		experimentNameLabelKey: exp.Name,
	}
}
