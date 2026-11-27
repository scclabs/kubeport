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

// EffectivePoolProvisioning returns the canonical provisioning tier of pool
// ("ondemand", "tidal", "iaas-spot", or "shared-devbox").
func EffectivePoolProvisioning(pool *workspacev1alpha1.ResourcePoolSpec) string {
	if pool == nil {
		return wellknown.ProvisioningOnDemand
	}
	if p := strings.TrimSpace(pool.Provisioning); p != "" {
		return p
	}
	if IsTidalPoolSpec(pool) {
		return wellknown.ProvisioningTidal
	}
	return wellknown.ProvisioningOnDemand
}

// EffectivePoolSpec returns a copy of pool.Spec with platform-managed defaults
// applied, synthesizing the managed Tidal pool taint when nodeSelector is configured.
func EffectivePoolSpec(pool *workspacev1alpha1.ResourcePool) *workspacev1alpha1.ResourcePoolSpec {
	if pool == nil {
		return nil
	}
	out := pool.Spec.DeepCopy()
	if (IsTidalPoolSpec(out) || EffectivePoolProvisioning(out) == wellknown.ProvisioningTidal) && len(out.NodeSelector) > 0 {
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

// ResolveWorkspaceQueue picks the Kueue LocalQueue name for a workload in ws.
// An explicitQueue always wins. When explicitQueue is empty and poolOmitted is true,
// it resolves to "spot" (for preemptible workloads when Spot queues are enabled) or "ondemand".
func ResolveWorkspaceQueue(ws *workspacev1alpha1.Workspace, explicitQueue string, preemptible, poolOmitted bool) string {
	if q := strings.TrimSpace(explicitQueue); q != "" {
		return q
	}
	if !poolOmitted {
		return ""
	}
	hasOnDemand, hasSpot := workspaceQueueCapabilities(ws)
	return ResolveDefaultQueue("", preemptible, hasOnDemand, hasSpot)
}

func workspaceQueueCapabilities(ws *workspacev1alpha1.Workspace) (hasOnDemand, hasSpot bool) {
	if ws == nil {
		return false, false
	}
	if len(ws.Status.Queues) > 0 {
		for _, q := range ws.Status.Queues {
			switch q.Name {
			case wellknown.QueueOnDemand:
				hasOnDemand = true
			case wellknown.QueueSpot:
				hasSpot = true
			}
		}
		return hasOnDemand, hasSpot
	}
	if len(ws.Spec.ResourcePools) > 0 && len(ws.Spec.ComputeQuotas) == 0 && len(ws.Spec.SubQueues) == 0 && ws.Spec.SpotQuota == nil {
		return false, false
	}
	hasOnDemand = true
	hasSpot = ws.Spec.SpotQuota == nil || ws.Spec.SpotQuota.Enabled == nil || *ws.Spec.SpotQuota.Enabled
	return hasOnDemand, hasSpot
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

// ValidatePoolAccess enforces workspace-to-pool allowlists and pool provisioning
// constraints (e.g. shared-devbox pools only admit DevBox workloads, and IaaS spot
// / tidal pools reject online InferService workloads unless allowPreemptible is set).
func ValidatePoolAccess(ws *workspacev1alpha1.Workspace, pool *workspacev1alpha1.ResourcePool, workloadKind string) error {
	return ValidatePoolAccessWithOptions(ws, pool, workloadKind, false)
}

// ValidatePoolAccessWithOptions enforces workspace-to-pool allowlists, pool
// provisioning constraints, and optional spot opt-in (allowSpot=true permits
// InferService workloads with spec.allowPreemptible=true on spot/tidal pools).
func ValidatePoolAccessWithOptions(ws *workspacev1alpha1.Workspace, pool *workspacev1alpha1.ResourcePool, workloadKind string, allowSpot bool) error {
	if pool == nil {
		return nil
	}
	if ws == nil && workloadKind != "" {
		return fmt.Errorf("workspace is required to validate access to resource pool %q", pool.Name)
	}
	if ws != nil && len(ws.Spec.ResourcePools) > 0 && !slices.Contains(ws.Spec.ResourcePools, pool.Name) {
		return fmt.Errorf("workspace %q is not authorized for resource pool %q", ws.Name, pool.Name)
	}
	if workloadKind != "" {
		prov := EffectivePoolProvisioning(&pool.Spec)
		if prov == wellknown.ProvisioningSharedDevBox && workloadKind != wellknown.WorkloadDevBox {
			return fmt.Errorf("resource pool %q is in %s provisioning mode and rejects %s workloads", pool.Name, wellknown.ProvisioningSharedDevBox, workloadKind)
		}
		if IsTidalPool(pool) || prov == wellknown.ProvisioningTidal {
			var allowed []string
			if pool.Spec.Availability != nil {
				allowed = pool.Spec.Availability.AllowedWorkloads
			}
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
		if prov == wellknown.ProvisioningIaaSSpot && workloadKind == wellknown.WorkloadInfer && !allowSpot {
			return fmt.Errorf("resource pool %q uses %s provisioning and rejects %s workloads", pool.Name, wellknown.ProvisioningIaaSSpot, workloadKind)
		}
	}
	return nil
}

// ApplyWorkloadQoS sets the pod's billing-mode metering label and
// PriorityClassName according to pool provisioning defaults, workload
// preemptibility, and any explicit PriorityClass override.
func ApplyWorkloadQoS(pod *corev1.Pod, pool *workspacev1alpha1.ResourcePoolSpec, explicitPriority string, preemptible bool) {
	if pod == nil {
		return
	}
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	isSpotPool := pool != nil && EffectivePoolProvisioning(pool) == wellknown.ProvisioningIaaSSpot
	if preemptible || isSpotPool {
		pod.Labels[wellknown.LabelBillingMode] = wellknown.BillingSpot
	} else if pool != nil {
		pod.Labels[wellknown.LabelBillingMode] = wellknown.BillingElastic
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
