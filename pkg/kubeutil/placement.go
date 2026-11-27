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
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

// EffectivePoolSpec returns a copy of pool.Spec with platform-managed defaults
// applied, synthesizing a pool nodeSelector when AutoAllocate is set without an
// explicit selector, and appending the dedicated/tidal workspace node taint when
// NodeSelector is non-empty.
func EffectivePoolSpec(pool *workspacev1alpha1.ResourcePool) *workspacev1alpha1.ResourcePoolSpec {
	if pool == nil {
		return nil
	}
	out := pool.Spec.DeepCopy()
	if out.AutoAllocate != nil && len(out.NodeSelector) == 0 {
		out.NodeSelector = map[string]string{wellknown.LabelNodePool: pool.Name}
	}
	if len(out.ReservedForWorkspaces) > 0 && len(out.NodeSelector) > 0 {
		out.Taints = appendPoolTaintIfMissing(out.Taints, wellknown.TaintDedicatedPool, pool.Name)
	}
	if IsTidalPoolSpec(out) && len(out.NodeSelector) > 0 {
		out.Taints = appendPoolTaintIfMissing(out.Taints, wellknown.TaintTidalPool, pool.Name)
	}
	return out
}

func appendPoolTaintIfMissing(taints []workspacev1alpha1.ResourcePoolTaint, key, value string) []workspacev1alpha1.ResourcePoolTaint {
	for _, t := range taints {
		if t.Key == key && t.Value == value {
			return taints
		}
	}
	return append(taints, workspacev1alpha1.ResourcePoolTaint{
		Key:    key,
		Value:  value,
		Effect: string(corev1.TaintEffectNoSchedule),
	})
}

// PlacementFor merges a ResourcePool's scheduling constraints with an
// InstanceType's hardware selectors and tolerations.
//
// Pool selectors land first and instance-type selectors overlay on top so every
// workload scheduled into a pool inherits the pool's node affinity and taint
// tolerations automatically.
func PlacementFor(pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec) (map[string]string, []corev1.Toleration) {
	var selector map[string]string
	if pool != nil && len(pool.NodeSelector) > 0 {
		selector = MergeMaps(selector, pool.NodeSelector)
	}
	if it != nil && len(it.NodeSelector) > 0 {
		selector = MergeMaps(selector, it.NodeSelector)
	}

	var tolerations []corev1.Toleration
	seen := map[corev1.Toleration]struct{}{}
	addTol := func(t corev1.Toleration) {
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		tolerations = append(tolerations, t)
	}
	if pool != nil {
		for _, pt := range pool.Taints {
			op := corev1.TolerationOpEqual
			if pt.Value == "" {
				op = corev1.TolerationOpExists
			}
			addTol(corev1.Toleration{
				Key:      pt.Key,
				Operator: op,
				Value:    pt.Value,
				Effect:   corev1.TaintEffect(pt.Effect),
			})
		}
	}
	if it != nil {
		if t := Toleration(it.Toleration); t != nil {
			addTol(*t)
		}
	}
	return selector, tolerations
}

// HardwareNodeSelector derives the mutually exclusive hardware nodeSelector
// (gpu.scclabs.dev/model and network.scclabs.dev/rdma) for logical-pool
// scheduling from an InstanceTypeSpec, intentionally leaving
// capacity.scclabs.dev/provisioning unset so Kueue ResourceFlavor injection picks it.
func HardwareNodeSelector(it *workspacev1alpha1.InstanceTypeSpec) map[string]string {
	if it == nil {
		return nil
	}
	sel := map[string]string{}
	if it.GPU != nil && *it.GPU > 0 {
		if m := strings.TrimSpace(it.GPUType); m != "" {
			sel[wellknown.LabelGPUModel] = nodealloc.GPUSlug(m)
		}
	} else {
		sel[wellknown.LabelGPUModel] = wellknown.GPUModelCPU
	}
	if it.RDMA {
		sel[wellknown.LabelNetworkRDMA] = "true"
	} else {
		sel[wellknown.LabelNetworkRDMA] = "false"
	}
	return sel
}

// PlacementForQueue returns pod nodeSelector and tolerations for queue-routed
// or physical-pool workloads. When pool != nil or queueName == "", it delegates
// identically to PlacementFor(pool, it). When pool == nil and queueName != "",
// it derives hardware node labels from HardwareNodeSelector(it), overlays
// it.NodeSelector, and preserves it.Toleration while omitting provisioning tier labels.
func PlacementForQueue(pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, queueName string) (map[string]string, []corev1.Toleration) {
	if pool != nil || strings.TrimSpace(queueName) == "" {
		return PlacementFor(pool, it)
	}
	var selector map[string]string
	if hw := HardwareNodeSelector(it); len(hw) > 0 {
		selector = MergeMaps(selector, hw)
	}
	if it != nil && len(it.NodeSelector) > 0 {
		selector = MergeMaps(selector, it.NodeSelector)
	}
	var tolerations []corev1.Toleration
	if it != nil {
		if t := Toleration(it.Toleration); t != nil {
			tolerations = append(tolerations, *t)
		}
	}
	return selector, tolerations
}

// ResolveDefaultQueue chooses the managed logical queue ("ondemand" or "spot")
// when explicitQueue is empty and the workspace has matching managed queues.
func ResolveDefaultQueue(explicitQueue string, preemptible, hasOnDemand, hasSpot bool) string {
	if q := strings.TrimSpace(explicitQueue); q != "" {
		return q
	}
	if preemptible && hasSpot {
		return wellknown.QueueSpot
	}
	if !preemptible && hasOnDemand {
		return wellknown.QueueOnDemand
	}
	return ""
}

// ValidateQueueAdmission enforces workload-class compatibility against the
// logical queue tier ("spot" rejects DevBox and non-preemptible InferService).
func ValidateQueueAdmission(workloadKind, queueName string, allowPreemptible bool) error {
	if strings.TrimSpace(queueName) != wellknown.QueueSpot {
		return nil
	}
	switch workloadKind {
	case wellknown.WorkloadDevBox:
		return fmt.Errorf("devbox workloads cannot use the %q queue; use %q", wellknown.QueueSpot, wellknown.QueueOnDemand)
	case wellknown.WorkloadInfer:
		if !allowPreemptible {
			return fmt.Errorf("infer workloads on the %q queue require allowPreemptible=true", wellknown.QueueSpot)
		}
	}
	return nil
}

// ValidatePoolAccess enforces workspace-to-pool allowlists and pool mode
// constraints (e.g. SharedDevBox pools only admit DevBox workloads, and spot
// node pools reject online InferService workloads unless allowPreemptible is set).
//
// ResourcePool.Spec.ReservedForWorkspaces is the single authoritative owner
// grant for dedicated pools: a workspace listed there is authorized without
// duplicating the pool name in Workspace.Spec.ResourcePools. For shared pools
// (empty ReservedForWorkspaces), a non-empty Workspace.Spec.ResourcePools acts
// as an allowlist restricting which shared pools the workspace may consume.
func ValidatePoolAccess(ws *workspacev1alpha1.Workspace, pool *workspacev1alpha1.ResourcePool, workloadKind string) error {
	return ValidatePoolAccessWithOptions(ws, pool, workloadKind, false)
}

// ValidatePoolAccessWithOptions enforces workspace-to-pool allowlists, pool mode
// constraints, and optional spot billing opt-in (allowSpot=true permits
// InferService workloads with spec.allowPreemptible=true on spot pools).
func ValidatePoolAccessWithOptions(ws *workspacev1alpha1.Workspace, pool *workspacev1alpha1.ResourcePool, workloadKind string, allowSpot bool) error {
	if pool == nil {
		return nil
	}
	switch {
	case len(pool.Spec.ReservedForWorkspaces) > 0:
		wsName := ""
		if ws != nil {
			wsName = ws.Name
		}
		if wsName == "" || !slices.Contains(pool.Spec.ReservedForWorkspaces, wsName) {
			return fmt.Errorf("resource pool %q is reserved for %v, not workspace %q", pool.Name, pool.Spec.ReservedForWorkspaces, wsName)
		}
	case ws == nil && workloadKind != "":
		return fmt.Errorf("workspace is required to validate access to resource pool %q", pool.Name)
	case ws != nil && len(ws.Spec.ResourcePools) > 0 && !slices.Contains(ws.Spec.ResourcePools, pool.Name):
		return fmt.Errorf("workspace %q is not authorized for resource pool %q", ws.Name, pool.Name)
	}
	if workloadKind != "" {
		if pool.Spec.Mode == workspacev1alpha1.ResourcePoolModeSharedDevBox && workloadKind != wellknown.WorkloadDevBox {
			return fmt.Errorf("resource pool %q is in SharedDevBox mode and rejects %s workloads", pool.Name, workloadKind)
		}
		if IsTidalPool(pool) {
			allowed := pool.Spec.Availability.AllowedWorkloads
			if len(allowed) > 0 {
				if !slices.Contains(allowed, workloadKind) {
					return fmt.Errorf("tidal resource pool %q only admits %v workloads, not %s", pool.Name, allowed, workloadKind)
				}
				if workloadKind == wellknown.WorkloadInfer && !allowSpot {
					return fmt.Errorf("tidal resource pool %q requires allowPreemptible=true for %s workloads", pool.Name, workloadKind)
				}
			} else {
				switch workloadKind {
				case wellknown.WorkloadTrain, wellknown.WorkloadRL:
				case wellknown.WorkloadInfer:
					if !allowSpot {
						return fmt.Errorf("tidal resource pool %q rejects non-preemptible %s workloads (set allowPreemptible=true)", pool.Name, workloadKind)
					}
				default:
					return fmt.Errorf("tidal resource pool %q rejects %s workloads (only train, rl, or preemptible infer allowed)", pool.Name, workloadKind)
				}
			}
		}
		if pool.Spec.BillingMode == wellknown.BillingSpot && workloadKind == wellknown.WorkloadInfer && !allowSpot {
			return fmt.Errorf("resource pool %q uses spot billing and rejects %s workloads", pool.Name, workloadKind)
		}
	}
	return nil
}

// ApplyWorkloadQoS sets the pod's billing-mode metering label and
// PriorityClassName according to pool billing defaults, workload preemptibility,
// and any explicit PriorityClass override.
func ApplyWorkloadQoS(pod *corev1.Pod, pool *workspacev1alpha1.ResourcePoolSpec, explicitPriority string, preemptible bool) {
	if pod == nil {
		return
	}
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	isSpotPool := pool != nil && pool.BillingMode == wellknown.BillingSpot
	if preemptible {
		pod.Labels[wellknown.LabelBillingMode] = wellknown.BillingSpot
	} else if pool != nil && pool.BillingMode != "" {
		pod.Labels[wellknown.LabelBillingMode] = pool.BillingMode
	}
	if explicitPriority != "" {
		pod.Spec.PriorityClassName = explicitPriority
	} else if preemptible || isSpotPool {
		pod.Spec.PriorityClassName = wellknown.PrioritySpotOpportunistic
	}
}

// ApplyWorkloadQoSWithDefault applies ApplyWorkloadQoS and falls back to
// defaultPriority when neither explicitPriority nor spot preemption set a class.
func ApplyWorkloadQoSWithDefault(pod *corev1.Pod, pool *workspacev1alpha1.ResourcePoolSpec, explicitPriority, defaultPriority string, preemptible bool) {
	ApplyWorkloadQoS(pod, pool, explicitPriority, preemptible)
	if pod != nil && pod.Spec.PriorityClassName == "" && defaultPriority != "" {
		pod.Spec.PriorityClassName = defaultPriority
	}
}

// EnforceQueueQoS applies pool/workload QoS defaults and enforces logical queue
// labels and priority clamping: "spot" forces queue-class=Spot, billing-mode=spot,
// and clamps PriorityClassName to PrioritySpotOpportunistic unless already
// PriorityTidalBatch; "ondemand" sets queue-class=OnDemand and defaults
// billing-mode=ondemand if unset.
func EnforceQueueQoS(pod *corev1.Pod, pool *workspacev1alpha1.ResourcePoolSpec, queueName, explicitPriority, defaultPriority string, preemptible bool) {
	ApplyWorkloadQoSWithDefault(pod, pool, explicitPriority, defaultPriority, preemptible)
	if pod == nil {
		return
	}
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	switch strings.TrimSpace(queueName) {
	case wellknown.QueueSpot:
		pod.Labels[wellknown.LabelQueueClass] = wellknown.QueueClassSpot
		pod.Labels[wellknown.LabelBillingMode] = wellknown.BillingSpot
		if pod.Spec.PriorityClassName != wellknown.PriorityTidalBatch {
			pod.Spec.PriorityClassName = wellknown.PrioritySpotOpportunistic
		}
	case wellknown.QueueOnDemand:
		pod.Labels[wellknown.LabelQueueClass] = wellknown.QueueClassOnDemand
		if pod.Labels[wellknown.LabelBillingMode] == "" {
			pod.Labels[wellknown.LabelBillingMode] = wellknown.BillingElastic
		}
	}
}

// ExcludeNodesAffinity returns an Affinity that forbids scheduling onto any
// hostname listed in excludedNodes while preserving any existing rules.
func ExcludeNodesAffinity(base *corev1.Affinity, excludedNodes []string) *corev1.Affinity {
	if len(excludedNodes) == 0 {
		return base
	}
	var out *corev1.Affinity
	if base != nil {
		out = base.DeepCopy()
	} else {
		out = &corev1.Affinity{}
	}
	if out.NodeAffinity == nil {
		out.NodeAffinity = &corev1.NodeAffinity{}
	}
	req := corev1.NodeSelectorRequirement{
		Key:      corev1.LabelHostname,
		Operator: corev1.NodeSelectorOpNotIn,
		Values:   CopyStrings(excludedNodes),
	}
	if out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil ||
		len(out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms) == 0 {
		out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{req}}},
		}
		return out
	}
	for i := range out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
		term := &out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[i]
		term.MatchExpressions = append(term.MatchExpressions, req)
	}
	return out
}
