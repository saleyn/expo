/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CacheOptions returns the manager's cache configuration. The workloads, Service
// and Ingress that the controller owns are cached only when they carry the
// experiment label. Without this, Owns() would cache every Deployment, StatefulSet,
// ConfigMap, Service and Ingress in the cluster.
func CacheOptions() cache.Options {
	selector := labels.SelectorFromSet(labels.Set{experimentLabelKey: labelValueTrue})
	byObject := cache.ByObject{Label: selector}
	return cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&appsv1.Deployment{}:    byObject,
			&appsv1.StatefulSet{}:   byObject,
			&corev1.ConfigMap{}:     byObject,
			&corev1.Service{}:       byObject,
			&networkingv1.Ingress{}: byObject,
		},
	}
}
