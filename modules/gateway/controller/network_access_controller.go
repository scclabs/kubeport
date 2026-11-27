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
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/gateway/pkg/gatewaypack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const condEnforced = "Enforced"

// NetworkAccessPolicyReconciler compiles workspace-scoped NetworkAccessPolicy
// allowlists and blocklists into CiliumNetworkPolicy (when Cilium CRDs are
// installed) or standard Kubernetes NetworkPolicy objects, dynamically keeping
// registered HTTPGateway and SSHGateway data-plane peers reachable.
type NetworkAccessPolicyReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// SetupWithManager registers the network access policy controller.
func (r *NetworkAccessPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&gatewayv1alpha1.NetworkAccessPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.requestForWorkspace)).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(r.requestForNamespaceObj)).
		Watches(&networkingv1.NetworkPolicy{}, handler.EnqueueRequestsFromMapFunc(r.policiesForNetworkPolicy)).
		Watches(&gatewayv1alpha1.HTTPGateway{}, handler.EnqueueRequestsFromMapFunc(r.onePolicyPerNamespace)).
		Watches(&gatewayv1alpha1.SSHGateway{}, handler.EnqueueRequestsFromMapFunc(r.onePolicyPerNamespace)).
		Named("networkaccesspolicy").
		Complete(r)
}

func (r *NetworkAccessPolicyReconciler) requestForNamespaceObj(_ context.Context, obj client.Object) []reconcile.Request {
	wsName := strings.TrimSpace(obj.GetLabels()[wellknown.LabelWorkspace])
	if wsName == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{
			Namespace: wellknown.WorkspaceNamespace(wsName),
			Name:      "__workspace__",
		},
	}}
}

func (r *NetworkAccessPolicyReconciler) requestForWorkspace(_ context.Context, obj client.Object) []reconcile.Request {
	wsName := obj.GetName()
	if wsName == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{
			Namespace: wellknown.WorkspaceNamespace(wsName),
			Name:      "__workspace__",
		},
	}}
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
	if err := r.List(ctx, &list, client.InNamespace(ns)); err == nil && len(list.Items) > 0 {
		return []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(&list.Items[0])}}
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: ns, Name: "__workspace__"}}}
}

// onePolicyPerNamespace re-reconciles each workspace namespace whenever a cluster
// HTTPGateway or SSHGateway changes its tenancy or data-plane coordinates.
func (r *NetworkAccessPolicyReconciler) onePolicyPerNamespace(ctx context.Context, _ client.Object) []reconcile.Request {
	seenNS := map[string]reconcile.Request{}
	var list gatewayv1alpha1.NetworkAccessPolicyList
	if err := r.List(ctx, &list); err == nil {
		for i := range list.Items {
			ns := list.Items[i].Namespace
			if _, ok := seenNS[ns]; !ok {
				seenNS[ns] = reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])}
			}
		}
	}
	var workspaces workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &workspaces); err == nil {
		for i := range workspaces.Items {
			ns := wellknown.WorkspaceNamespace(workspaces.Items[i].Name)
			if _, ok := seenNS[ns]; !ok {
				seenNS[ns] = reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "__workspace__"}}
			}
		}
	}
	keys := make([]string, 0, len(seenNS))
	for ns := range seenNS {
		keys = append(keys, ns)
	}
	sort.Strings(keys)
	out := make([]reconcile.Request, 0, len(keys))
	for _, ns := range keys {
		out = append(out, seenNS[ns])
	}
	return out
}

// Reconcile compiles Workspace.spec.network together with all active NetworkAccessPolicy
// objects in the request namespace into CiliumNetworkPolicies (preferred) or standard
// Kubernetes NetworkPolicies and updates per-policy status.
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

	var wsObj workspacev1alpha1.Workspace
	var wsPtr *workspacev1alpha1.Workspace
	if err := r.Get(ctx, client.ObjectKey{Name: ws}, &wsObj); err == nil {
		if wsObj.DeletionTimestamp.IsZero() {
			wsPtr = &wsObj
		}
	} else if !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", ws, err)
	}

	var httpGWs gatewayv1alpha1.HTTPGatewayList
	if err := r.List(ctx, &httpGWs); err != nil {
		return ctrl.Result{}, fmt.Errorf("list httpgateways: %w", err)
	}
	var sshGWs gatewayv1alpha1.SSHGatewayList
	if err := r.List(ctx, &sshGWs); err != nil {
		return ctrl.Result{}, fmt.Errorf("list sshgateways: %w", err)
	}
	gatewayPeers := gatewaypack.GatewayPeersForWorkspace(wsPtr, httpGWs.Items, sshGWs.Items)

	opts := gatewaypack.WorkspaceCompileOptions{ProtectCloudMetadata: true}
	if wsPtr != nil {
		opts = gatewaypack.WorkspaceNetworkOptions(wsPtr)
	}
	effectivePolicies := gatewaypack.MergeWorkspacePolicies(wsPtr, list.Items)

	useCilium := crdInstalled(r.RESTMapper, gatewaypack.CiliumNetworkPolicyGVK)
	targetNamespaces := []string{req.Namespace}
	if buildNS := wellknown.BuildNamespace(ws); buildNS != "" && buildNS != req.Namespace {
		var bns corev1.Namespace
		if err := r.Get(ctx, client.ObjectKey{Name: buildNS}, &bns); err == nil && bns.DeletionTimestamp.IsZero() {
			targetNamespaces = append(targetNamespaces, buildNS)
		}
	}

	var hasEgress, hasIngress bool
	for _, targetNS := range targetNamespaces {
		eg, ing, requeue, syncErr := r.syncTargetNamespacePolicies(ctx, ws, targetNS, effectivePolicies, opts, gatewayPeers, useCilium)
		if syncErr != nil {
			return ctrl.Result{}, syncErr
		}
		if requeue {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		if targetNS == req.Namespace {
			hasEgress = eg
			hasIngress = ing
		}
	}

	for i := range list.Items {
		p := list.Items[i]
		if !p.DeletionTimestamp.IsZero() {
			continue
		}
		base := p.DeepCopy()
		updatePolicyStatus(&p, useCilium, hasEgress, hasIngress)
		if !apiequality.Semantic.DeepEqual(base.Status, p.Status) {
			if err := r.Status().Patch(ctx, &p, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("patch networkaccesspolicy %s/%s status: %w", p.Namespace, p.Name, err)
			}
		}
	}
	return ctrl.Result{}, nil
}

func (r *NetworkAccessPolicyReconciler) syncTargetNamespacePolicies(
	ctx context.Context,
	ws, targetNS string,
	effectivePolicies []gatewayv1alpha1.NetworkAccessPolicy,
	opts gatewaypack.WorkspaceCompileOptions,
	gatewayPeers []gatewaypack.GatewayPeer,
	useCilium bool,
) (hasEgress, hasIngress, requeue bool, err error) {
	if useCilium {
		egressCNP, ingressCNP := gatewaypack.CompileWorkspaceCiliumPoliciesWithOptions(ws, targetNS, effectivePolicies, opts, gatewayPeers...)
		if err := r.syncCiliumPolicy(ctx, targetNS, gatewaypack.WorkspaceEgressNetworkPolicyName, egressCNP); err != nil {
			if apierrors.IsNotFound(err) {
				return false, false, true, nil
			}
			return false, false, false, err
		}
		if err := r.syncCiliumPolicy(ctx, targetNS, gatewaypack.WorkspaceIngressNetworkPolicyName, ingressCNP); err != nil {
			if apierrors.IsNotFound(err) {
				return false, false, true, nil
			}
			return false, false, false, err
		}
		// Remove legacy standard NetworkPolicies so Cilium and K8s NetworkPolicy never conflict.
		if err := r.syncNetworkPolicy(ctx, targetNS, gatewaypack.WorkspaceEgressNetworkPolicyName, nil); err != nil {
			return false, false, false, err
		}
		if err := r.syncNetworkPolicy(ctx, targetNS, gatewaypack.WorkspaceIngressNetworkPolicyName, nil); err != nil {
			return false, false, false, err
		}
		return egressCNP != nil, ingressCNP != nil, false, nil
	}

	egressNP, ingressNP := gatewaypack.CompileWorkspaceNetworkPoliciesWithOptions(ws, targetNS, effectivePolicies, opts, gatewayPeers...)
	if err := r.syncNetworkPolicy(ctx, targetNS, gatewaypack.WorkspaceEgressNetworkPolicyName, egressNP); err != nil {
		if apierrors.IsNotFound(err) {
			return false, false, true, nil
		}
		return false, false, false, err
	}
	if err := r.syncNetworkPolicy(ctx, targetNS, gatewaypack.WorkspaceIngressNetworkPolicyName, ingressNP); err != nil {
		if apierrors.IsNotFound(err) {
			return false, false, true, nil
		}
		return false, false, false, err
	}
	return egressNP != nil, ingressNP != nil, false, nil
}

func (r *NetworkAccessPolicyReconciler) syncCiliumPolicy(ctx context.Context, ns, name string, desired *unstructured.Unstructured) error {
	if desired == nil {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gatewaypack.CiliumNetworkPolicyGVK)
		obj.SetNamespace(ns)
		obj.SetName(name)
		return kubeutil.DeleteIfExists(ctx, r.Client, obj)
	}
	return applyUnstructured(ctx, r.Client, desired)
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

func updatePolicyStatus(p *gatewayv1alpha1.NetworkAccessPolicy, useCilium, hasEgress, hasIngress bool) {
	engine := gatewaypack.EngineNetworkPolicy
	if useCilium {
		engine = gatewaypack.EngineCilium
	}
	p.Status.Engine = engine

	norm, valErr := gatewaypack.ValidateNetworkAccessPolicy(p)
	if valErr != nil {
		p.Status.Phase = wellknown.PhaseInvalid
		p.Status.EffectiveCIDRCount = 0
		p.Status.EffectiveDomainCount = 0
		p.Status.UnenforcedDomainCount = 0
		p.Status.NetworkPolicies = nil
		p.Status.CiliumPolicies = nil
		p.Status.EnforcedTargets = nil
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
		p.Status.EffectiveDomainCount = 0
		p.Status.UnenforcedDomainCount = int32(len(norm.Domains))
		p.Status.NetworkPolicies = nil
		p.Status.CiliumPolicies = nil
		p.Status.EnforcedTargets = nil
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
	kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Validated",
		Message: "policy spec is valid", ObservedGeneration: p.Generation,
	})

	ciliumEnforcesDomains := useCilium && norm.Mode == "Allowlist" && (norm.Direction == "Egress" || norm.Direction == "Both")
	var effDomains, unenforcedDomains int32
	if ciliumEnforcesDomains {
		effDomains = int32(len(norm.Domains))
	} else {
		unenforcedDomains = int32(len(norm.Domains))
	}

	portBlockRequiresCilium := !useCilium && gatewaypack.HasPortScopedBlocklist(norm)
	var effCIDRs int32
	if !portBlockRequiresCilium {
		effCIDRs = int32(len(norm.CIDRs))
	}

	p.Status.EffectiveCIDRCount = effCIDRs
	p.Status.EffectiveDomainCount = effDomains
	p.Status.UnenforcedDomainCount = unenforcedDomains

	applied := appliedPoliciesForDirection(norm, hasEgress, hasIngress)
	if useCilium {
		p.Status.CiliumPolicies = applied
		p.Status.NetworkPolicies = nil
	} else {
		p.Status.NetworkPolicies = applied
		p.Status.CiliumPolicies = nil
	}

	var targets []string
	if len(applied) > 0 {
		if useCilium {
			targets = append(targets, "cilium")
		} else {
			targets = append(targets, "networkpolicy")
		}
	}
	if (norm.Direction == "Ingress" || norm.Direction == "Both") && norm.Scope != gatewaypack.ScopePod && len(norm.CIDRs) > 0 {
		targets = append(targets, "http-gateway", "ssh-gateway")
	}
	p.Status.EnforcedTargets = targets

	switch {
	case portBlockRequiresCilium:
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "PortBlocklistRequiresCilium",
			Message:            "port-scoped Blocklist rules require CiliumNetworkPolicy (standard NetworkPolicy IPBlock.Except cannot scope to ports)",
			ObservedGeneration: p.Generation,
		})
	case effCIDRs == 0 && effDomains == 0 && unenforcedDomains > 0:
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "DomainsRequireCilium",
			Message:            fmt.Sprintf("%d domain entry(ies) require Cilium toFQDNs (egress Allowlist); standard NetworkPolicy enforces CIDRs only", unenforcedDomains),
			ObservedGeneration: p.Generation,
		})
	case unenforcedDomains > 0:
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionFalse, Reason: "PartiallyEnforced",
			Message:            fmt.Sprintf("enforced %d CIDR(s) via %s; %d domain entry(ies) not enforced without Cilium egress Allowlist", effCIDRs, engine, unenforcedDomains),
			ObservedGeneration: p.Generation,
		})
	case norm.Direction == "Ingress" && norm.Scope == gatewaypack.ScopeGateway && effCIDRs > 0:
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionTrue, Reason: "GatewayOnly",
			Message:            fmt.Sprintf("enforced %d client-IP CIDR(s) on http-gateway and ssh-gateway", effCIDRs),
			ObservedGeneration: p.Generation,
		})
	default:
		kubeutil.SetCondition(&p.Status.Conditions, &metav1.Condition{
			Type: condEnforced, Status: metav1.ConditionTrue, Reason: "Enforced",
			Message:            fmt.Sprintf("enforced %d CIDR(s) and %d domain(s) via %s (%s)", effCIDRs, effDomains, engine, strings.Join(targets, ", ")),
			ObservedGeneration: p.Generation,
		})
	}
	p.Status.ObservedGeneration = p.Generation
}

func appliedPoliciesForDirection(norm *gatewaypack.NormalizedPolicy, hasEgress, hasIngress bool) []string {
	var out []string
	if (norm.Direction == "Egress" || norm.Direction == "Both") && hasEgress {
		out = append(out, gatewaypack.WorkspaceEgressNetworkPolicyName)
	}
	if (norm.Direction == "Ingress" || norm.Direction == "Both") && norm.Scope != gatewaypack.ScopeGateway && hasIngress {
		out = append(out, gatewaypack.WorkspaceIngressNetworkPolicyName)
	}
	return out
}
