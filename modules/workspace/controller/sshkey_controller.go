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

package controller

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// SSHKeyReconciler validates registered public keys and publishes their
// fingerprint.
//
// The workspace reconcile is what injects the keys, so this reconciler does not
// write any workload state: it answers "is this line a key sshd will accept,
// and is it the key the user thinks it is?" and reports the answer as a
// condition plus the OpenSSH SHA256 fingerprint the user can compare against
// `ssh-keygen -l`.
type SSHKeyReconciler struct {
	client.Client
}

// condParsed reports whether the public key parses.
const condParsed = "Parsed"

// SetupWithManager registers the key validator.
func (r *SSHKeyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.SSHKey{}).
		Named("sshkey").
		Complete(r)
}

// Reconcile parses the key and publishes the verdict.
func (r *SSHKeyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var k workspacev1alpha1.SSHKey
	if err := r.Get(ctx, req.NamespacedName, &k); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := k.DeepCopy()

	cond := metav1.Condition{
		Type:               condParsed,
		Status:             metav1.ConditionTrue,
		Reason:             "Valid",
		Message:            "public key parses",
		ObservedGeneration: k.Generation,
	}
	if k.Spec.Owner == "" {
		cond.Status = metav1.ConditionFalse
		cond.Reason = "InvalidSpec"
		cond.Message = "spec.owner is required: name the WorkspaceMember the key belongs to"
		k.Status.Fingerprint = ""
		kubeutil.SetCondition(&k.Status.Conditions, &cond)
		k.Status.ObservedGeneration = k.Generation
		if err := r.Status().Patch(ctx, &k, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("patch sshkey status: %w", err)
		}
		return ctrl.Result{}, nil
	}

	keyType, blob, comment, err := tenancy.ParseSSHKey(k.Spec.PublicKey)
	switch {
	case err != nil:
		cond.Status = metav1.ConditionFalse
		cond.Reason = "InvalidKey"
		cond.Message = err.Error()
		k.Status.Fingerprint = ""
	case k.Spec.Type != "" && k.Spec.Type != keyType:
		// The declared type is a footgun: it is what the printer column and any
		// UI shows, so a mismatch must be an error rather than silently
		// overwritten.
		cond.Status = metav1.ConditionFalse
		cond.Reason = "TypeMismatch"
		cond.Message = fmt.Sprintf("spec.type is %q but the key body is %q", k.Spec.Type, keyType)
		k.Status.Fingerprint = ""
	default:
		fp := tenancy.Fingerprint(blob)
		if k.Spec.Type == "" {
			k.Spec.Type = keyType
		}
		if k.Spec.Comment == "" {
			k.Spec.Comment = comment
		}
		if k.Spec.Type != base.Spec.Type || k.Spec.Comment != base.Spec.Comment {
			if err := r.Patch(ctx, &k, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("patch sshkey spec: %w", err)
			}
			base = k.DeepCopy()
			cond.ObservedGeneration = k.Generation
		}
		k.Status.Fingerprint = fp
	}

	kubeutil.SetCondition(&k.Status.Conditions, &cond)
	k.Status.ObservedGeneration = k.Generation
	if err := r.Status().Patch(ctx, &k, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, fmt.Errorf("patch sshkey status: %w", err)
	}
	return ctrl.Result{}, nil
}
