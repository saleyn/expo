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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// ownsObject reports whether obj belongs to exp. The controller owner
// reference decides. An object without one, such as after a delete that
// orphaned it, belongs to exp when it carries the labels the controller puts
// on exp's objects.
func ownsObject(exp *experimentalv1.Experiment, obj client.Object) bool {
	if owner := metav1.GetControllerOf(obj); owner != nil {
		return owner.UID == exp.UID
	}
	labels := obj.GetLabels()
	return labels[labelManagedBy] == labelValueExpo && labels[experimentNameLabelKey] == exp.Name
}

// checkOwnership returns an error when an object with obj's name exists and
// does not belong to exp. An apply forces ownership, so without this check an
// experiment whose derived name matches another object would overwrite it, and
// Kubernetes would delete it with the experiment. The read goes to the API
// server, because the cache holds only objects with the experiment label.
func (r *ExperimentReconciler) checkOwnership(ctx context.Context, exp *experimentalv1.Experiment,
	obj client.Object) error {
	current, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("%T is not an API object", obj)
	}
	if err := r.reader().Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to check the owner of %s: %w", obj.GetName(), err)
	}
	if !ownsObject(exp, current) {
		return fmt.Errorf("%s %s exists and does not belong to this experiment",
			obj.GetObjectKind().GroupVersionKind().Kind, obj.GetName())
	}
	return nil
}

// deleteOwned deletes the object of obj's type with the given name when it
// belongs to exp. A missing object, or one that belongs to something else, is
// left alone. The controller's objects carry the experiment label, so the read
// comes from the cache and a pass with nothing to delete makes no API call. An
// object created moments ago may not be in the cache yet; its watch event
// reconciles the experiment again.
func (r *ExperimentReconciler) deleteOwned(ctx context.Context, exp *experimentalv1.Experiment,
	obj client.Object, name string) error {
	key := client.ObjectKey{Namespace: exp.Namespace, Name: name}
	if err := r.Get(ctx, key, obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !ownsObject(exp, obj) {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, obj))
}
