// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package kubeutil holds stateless helpers shared by every controller:
// merge patching, owner references and condition bookkeeping. It must never
// import a modules/* package.
package kubeutil

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PatchObject applies a server-side merge patch of obj's current state.
//
// It patches only the fields present in the supplied object, which keeps
// status writers from clobbering concurrent spec edits.
func PatchObject(ctx context.Context, c client.Client, obj client.Object, patch client.Patch) error {
	if err := c.Patch(ctx, obj, patch); err != nil {
		return fmt.Errorf("patch %s %s: %w", obj.GetObjectKind().GroupVersionKind().Kind, obj.GetName(), err)
	}
	return nil
}

// MergeFrom patches the live object with the fields set on desired.
func MergeFrom(ctx context.Context, c client.Client, desired client.Object) error {
	return PatchObject(ctx, c, desired, client.MergeFrom(desired.DeepCopyObject().(client.Object)))
}

// StatusPatch writes only the status subresource of obj.
func StatusPatch(ctx context.Context, c client.Client, obj, base client.Object) error {
	return c.Status().Patch(ctx, obj, client.MergeFrom(base))
}

// IsControlledBy reports whether child is controlled by owner.
func IsControlledBy(child, owner metav1.Object) bool {
	ref := metav1.GetControllerOf(child)
	if ref == nil {
		return false
	}
	return ref.UID == owner.GetUID()
}

// SetCondition writes or replaces a condition on obj's condition slice and
// reports whether anything changed. Callers persist the result themselves.
//
// The condition is passed by pointer because metav1.Condition is ~96 bytes;
// controllers set many conditions per reconcile.
func SetCondition(conditions *[]metav1.Condition, condition *metav1.Condition) bool {
	if condition == nil {
		return false
	}
	return meta.SetStatusCondition(conditions, *condition)
}

// RemoveCondition deletes a condition by type and reports whether it changed.
func RemoveCondition(conditions *[]metav1.Condition, conditionType string) bool {
	return meta.RemoveStatusCondition(conditions, conditionType)
}

// IsConditionTrue reports whether the given condition type is True.
func IsConditionTrue(conditions []metav1.Condition, conditionType string) bool {
	return meta.IsStatusConditionTrue(conditions, conditionType)
}

// KeyOf returns the namespaced name of obj for logging.
func KeyOf(obj client.Object) types.NamespacedName {
	return types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}
}

// ObjectRef is a lightweight, JSON-friendly reference used by hub payloads
// where a typed k8s object would be too heavy.
type ObjectRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// RefOf builds an ObjectRef from any typed object.
func RefOf(scheme *runtime.Scheme, obj runtime.Object) (ObjectRef, error) {
	gvks, _, err := scheme.ObjectKinds(obj)
	if err != nil {
		return ObjectRef{}, err
	}
	if len(gvks) == 0 {
		return ObjectRef{}, fmt.Errorf("no GVK registered for %T", obj)
	}
	o, ok := obj.(client.Object)
	if !ok {
		return ObjectRef{}, fmt.Errorf("%T is not a client.Object", obj)
	}
	return ObjectRef{
		APIVersion: gvks[0].GroupVersion().String(),
		Kind:       gvks[0].Kind,
		Namespace:  o.GetNamespace(),
		Name:       o.GetName(),
	}, nil
}
