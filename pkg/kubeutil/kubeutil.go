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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// StatusPatch writes only the status subresource of obj.
func StatusPatch(ctx context.Context, c client.Client, obj, base client.Object) error {
	return c.Status().Patch(ctx, obj, client.MergeFrom(base))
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
