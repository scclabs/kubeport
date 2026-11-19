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

package kubeutil

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/scclabs/kubeport/apis/wellknown"
)

// EnsureNamespace creates ns when absent and returns whether it created it.
//
// Namespaces are never adopted across tenants: if one already exists with a
// different workspace label the caller gets an error rather than silently
// sharing another tenant's namespace.
func EnsureNamespace(ctx context.Context, c client.Client, ns, tenant string, owner metav1.Object) (bool, error) {
	var existing corev1.Namespace
	err := c.Get(ctx, client.ObjectKey{Name: ns}, &existing)
	if err == nil {
		if tenant != "" {
			if bound := existing.Labels[wellknown.LabelWorkspace]; bound != "" && bound != tenant {
				return false, fmt.Errorf("namespace %s already belongs to workspace %s", ns, bound)
			}
			if existing.Labels[wellknown.LabelWorkspace] == "" {
				if existing.Labels == nil {
					existing.Labels = map[string]string{}
				}
				existing.Labels[wellknown.LabelWorkspace] = tenant
				if err := c.Update(ctx, &existing); err != nil {
					return false, fmt.Errorf("label namespace %s: %w", ns, err)
				}
			}
		}
		return false, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("get namespace %s: %w", ns, err)
	}

	obj := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   ns,
			Labels: map[string]string{wellknown.LabelWorkspace: tenant},
		},
	}
	if owner != nil {
		obj.OwnerReferences = []metav1.OwnerReference{OwnerRef(owner)}
	}
	if err := c.Create(ctx, obj); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return false, nil
		}
		return false, fmt.Errorf("create namespace %s: %w", ns, err)
	}
	return true, nil
}

// EnsureResourceQuota creates or updates a tenant resource quota.
//
// Quota is the loud half of tenancy: a workload that exceeds it is rejected at
// admission instead of silently starving its neighbours.
func EnsureResourceQuota(ctx context.Context, c client.Client, ns, name string, hard corev1.ResourceList, owner metav1.Object) error {
	desired := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app.kubernetes.io/managed-by": "kubeport"}},
		Spec:       corev1.ResourceQuotaSpec{Hard: hard},
	}
	if owner != nil {
		desired.OwnerReferences = []metav1.OwnerReference{OwnerRef(owner)}
	}
	var existing corev1.ResourceQuota
	err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &existing)
	if apierrors.IsNotFound(err) {
		if err := c.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create resourcequota %s/%s: %w", ns, name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get resourcequota %s/%s: %w", ns, name, err)
	}
	existing.Spec.Hard = hard
	if err := c.Update(ctx, &existing); err != nil {
		return fmt.Errorf("update resourcequota %s/%s: %w", ns, name, err)
	}
	return nil
}

// EnsureServiceAccount creates a tenant service account used by gateway and
// build pods so they never fall back to the default account.
func EnsureServiceAccount(ctx context.Context, c client.Client, ns, name string, owner metav1.Object) error {
	var existing corev1.ServiceAccount
	err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get serviceaccount %s/%s: %w", ns, name, err)
	}
	obj := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	if owner != nil {
		obj.OwnerReferences = []metav1.OwnerReference{OwnerRef(owner)}
	}
	if err := c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create serviceaccount %s/%s: %w", ns, name, err)
	}
	return nil
}

// ListPods lists pods in ns matching the selector.
func ListPods(ctx context.Context, c client.Client, ns string, selector map[string]string) ([]corev1.Pod, error) {
	var list corev1.PodList
	opts := []client.ListOption{}
	if ns != "" {
		opts = append(opts, client.InNamespace(ns))
	}
	if len(selector) > 0 {
		opts = append(opts, client.MatchingLabelsSelector{Selector: labels.SelectorFromSet(selector)})
	}
	if err := c.List(ctx, &list, opts...); err != nil {
		return nil, fmt.Errorf("list pods in %q: %w", ns, err)
	}
	return list.Items, nil
}

// NamespaceExists reports whether ns exists and is not terminating.
func NamespaceExists(ctx context.Context, c client.Client, ns string) (bool, error) {
	var obj corev1.Namespace
	err := c.Get(ctx, client.ObjectKey{Name: ns}, &obj)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get namespace %s: %w", ns, err)
	}
	return obj.Status.Phase != corev1.NamespaceTerminating, nil
}

// DeleteIfExists deletes obj, ignoring NotFound.
func DeleteIfExists(ctx context.Context, c client.Client, obj client.Object) error {
	if err := c.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete %T %s: %w", obj, obj.GetName(), err)
	}
	return nil
}

// RequireWorkspaceLabel returns the workspace a namespaced object belongs to.
func RequireWorkspaceLabel(obj client.Object) string {
	if obj == nil {
		return ""
	}
	return obj.GetLabels()[wellknown.LabelWorkspace]
}

// ApplyLabels merges labels into obj and reports whether anything changed.
func ApplyLabels(obj client.Object, want map[string]string) bool {
	cur := obj.GetLabels()
	changed := false
	if cur == nil {
		cur = map[string]string{}
	}
	for k, v := range want {
		if cur[k] != v {
			cur[k] = v
			changed = true
		}
	}
	if changed {
		obj.SetLabels(cur)
	}
	return changed
}

// ApplyAnnotation merges one annotation and reports whether it changed.
func ApplyAnnotation(obj client.Object, key, value string) bool {
	cur := obj.GetAnnotations()
	if cur[key] == value {
		return false
	}
	if cur == nil {
		cur = map[string]string{}
	}
	cur[key] = value
	obj.SetAnnotations(cur)
	return true
}

// RemoveAnnotation deletes one annotation and reports whether it changed.
func RemoveAnnotation(obj client.Object, key string) bool {
	cur := obj.GetAnnotations()
	if _, ok := cur[key]; !ok {
		return false
	}
	delete(cur, key)
	obj.SetAnnotations(cur)
	return true
}

// HasFinalizer reports whether obj carries finalizer.
func HasFinalizer(obj metav1.Object, finalizer string) bool {
	for _, f := range obj.GetFinalizers() {
		if f == finalizer {
			return true
		}
	}
	return false
}

// AddFinalizer appends finalizer and reports whether it changed.
func AddFinalizer(obj metav1.Object, finalizer string) bool {
	if HasFinalizer(obj, finalizer) {
		return false
	}
	obj.SetFinalizers(append(obj.GetFinalizers(), finalizer))
	return true
}

// RemoveFinalizer drops finalizer and reports whether it changed.
func RemoveFinalizer(obj metav1.Object, finalizer string) bool {
	fins := obj.GetFinalizers()
	for i, f := range fins {
		if f == finalizer {
			obj.SetFinalizers(append(fins[:i], fins[i+1:]...))
			return true
		}
	}
	return false
}
