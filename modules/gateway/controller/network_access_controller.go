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
	"maps"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const condEnforced = "Enforced"

// NetworkAccessPolicyReconciler compiles workspace-scoped NetworkAccessPolicy
// allowlists and blocklists into workspace Kubernetes NetworkPolicy objects.
type NetworkAccessPolicyReconciler struct {
	client.Client
}

// SetupWithManager registers the network access policy controller.
func (r *NetworkAccessPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.NetworkAccessPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&networkingv1.NetworkPolicy{}, handler.EnqueueRequestsFromMapFunc(r.policiesForNetworkPolicy)).
		Named("networkaccesspolicy").
		Complete(r)
}

func (r *NetworkAccessPolicyReconciler) policiesForNetworkPolicy(ctx context.Context, obj client.Object) []reconcile.Request {
	if obj.GetLabels()[gatewaypack.LabelManagedByNetACL] != "true" {
		return nil
	}
	ns := obj.GetNamespace()
	if ns == "" {
		return nil
	}
	var list gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil || len(list.Items) == 0 {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(&list.Items[0])}}
}

// Reconcile compiles all active policies in the request namespace into the
// workspace egress/ingress NetworkPolicies and updates per-policy status.
func (r *NetworkAccessPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.Namespace == "" {
		return ctrl.Result{}, nil
	}
	var list gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &list, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, fmt.Errorf("list networkaccesspolicies in %s: %w", req.Namespace, err)
	}

	ws := req.Namespace
	for i := range list.Items {
		if w := strings.TrimSpace(list.Items[i].Spec.Workspace); w != "" && wellknown.WorkspaceNamespace(w) == req.Namespace {
			ws = w
			break
		}
	}

	egressNP, ingressNP := gatewaypack.CompileWorkspaceNetworkPolicies(ws, req.Namespace, list.Items)

	if err := r.syncNetworkPolicy(ctx, req.Namespace, gatewaypack.WorkspaceEgressNetworkPolicyName, egressNP); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.syncNetworkPolicy(ctx, req.Namespace, gatewaypack.WorkspaceIngressNetworkPolicyName, ingressNP); err != nil {
		return ctrl.Result{}, err
	}

	hasEgress := egressNP != nil
	hasIngress := ingressNP != nil

	for i := range list.Items {
		p := list.Items[i]
		if !p.DeletionTimestamp.IsZero() {
			continue
		}
		base := p.DeepCopy()
		updatePolicyStatus(&p, hasEgress, hasIngress)
		if !apiequality.Semantic.DeepEqual(base.Status, p.Status) {
			if err := r.Status().Patch(ctx, &p, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("patch networkaccesspolicy %s/%s status: %w", p.Namespace, p.Name, err)
			}
		}
	}
	return ctrl.Result{}, nil
}

func (r *NetworkAccessPolicyReconciler) syncNetworkPolicy(ctx context.Context, ns, name string, desired *networkingv1.NetworkPolicy) error {
	var cur networkingv1.NetworkPolicy
	key := client.ObjectKey{Namespace: ns, Name: name}
	err := r.Get(ctx, key, &cur)
	if desired == nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get networkpolicy %s/%s: %w", ns, name, err)
		}
		if err := r.Delete(ctx, &cur); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete networkpolicy %s/%s: %w", ns, name, err)
		}
		return nil
	}
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create networkpolicy %s/%s: %w", ns, name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get networkpolicy %s/%s: %w", ns, name, err)
	}
	if apiequality.Semantic.DeepEqual(cur.Spec, desired.Spec) && maps.Equal(cur.Labels, desired.Labels) {
		return nil
	}
	cur.Spec = desired.Spec
	cur.Labels = desired.Labels
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update networkpolicy %s/%s: %w", ns, name, err)
	}
	return nil
}

func updatePolicyStatus(p *gatewayv1alpha1.NetworkAccessPolicy, hasEgress, hasIngress bool) {
	norm, valErr := gatewaypack.ValidateNetworkAccessPolicy(p)
	if valErr != nil {
		p.Status.Phase = phaseInvalid
		p.Status.EffectiveCIDRCount = 0
		p.Status.UnenforcedDomainCount = 0
		p.Status.NetworkPolicies = nil
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: valErr.Error(), ObservedGeneration: p.Generation,
		})
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: valErr.Error(), ObservedGeneration: p.Generation,
		})
		p.Status.ObservedGeneration = p.Generation
		return
	}

	if p.Spec.Disabled {
		p.Status.Phase = gatewaypack.PhaseDisabled
		p.Status.EffectiveCIDRCount = 0
		p.Status.UnenforcedDomainCount = int32(len(norm.Domains))
		p.Status.NetworkPolicies = nil
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
			Message: "policy spec is valid", ObservedGeneration: p.Generation,
		})
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "Disabled",
			Message: "policy is disabled", ObservedGeneration: p.Generation,
		})
		p.Status.ObservedGeneration = p.Generation
		return
	}

	p.Status.Phase = wellknown.PhaseRunning
	p.Status.EffectiveCIDRCount = int32(len(norm.CIDRs))
	p.Status.UnenforcedDomainCount = int32(len(norm.Domains))
	p.Status.NetworkPolicies = appliedPoliciesForDirection(norm, hasEgress, hasIngress)

	kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "policy spec is valid", ObservedGeneration: p.Generation,
	})
	if len(norm.CIDRs) > 0 {
		msg := fmt.Sprintf("enforcing %d CIDR rule(s) via %s", len(norm.CIDRs), strings.Join(p.Status.NetworkPolicies, ", "))
		if len(norm.Domains) > 0 {
			msg += fmt.Sprintf("; %d domain entry(ies) require an L7/FQDN CNI", len(norm.Domains))
		}
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionTrue, Reason: "Applied",
			Message: msg, ObservedGeneration: p.Generation,
		})
	} else {
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "DomainsRequireL7CNI",
			Message:            fmt.Sprintf("%d domain entry(ies) recorded; standard Kubernetes NetworkPolicy requires an L7/FQDN CNI for domain enforcement", len(norm.Domains)),
			ObservedGeneration: p.Generation,
		})
	}
	p.Status.ObservedGeneration = p.Generation
}

func appliedPoliciesForDirection(norm *gatewaypack.NormalizedPolicy, hasEgress, hasIngress bool) []string {
	if len(norm.CIDRs) == 0 {
		return nil
	}
	var out []string
	if (norm.Direction == "Egress" || norm.Direction == "Both") && hasEgress {
		out = append(out, gatewaypack.WorkspaceEgressNetworkPolicyName)
	}
	if (norm.Direction == "Ingress" || norm.Direction == "Both") && hasIngress {
		out = append(out, gatewaypack.WorkspaceIngressNetworkPolicyName)
	}
	return out
}
