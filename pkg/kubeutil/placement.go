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

	corev1 "k8s.io/api/core/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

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

// ValidatePoolAccess enforces workspace-to-pool allowlists and pool mode
// constraints (e.g. SharedDevBox pools only admit DevBox / AICoder workloads).
func ValidatePoolAccess(ws *workspacev1alpha1.Workspace, pool *workspacev1alpha1.ResourcePool, workloadKind string) error {
	if pool == nil {
		return nil
	}
	if ws != nil && len(ws.Spec.ResourcePools) > 0 && !slices.Contains(ws.Spec.ResourcePools, pool.Name) {
		return fmt.Errorf("workspace %q is not authorized for resource pool %q", ws.Name, pool.Name)
	}
	if len(pool.Spec.ReservedForWorkspaces) > 0 {
		wsName := ""
		if ws != nil {
			wsName = ws.Name
		}
		if wsName == "" || !slices.Contains(pool.Spec.ReservedForWorkspaces, wsName) {
			return fmt.Errorf("resource pool %q is reserved for %v, not workspace %q", pool.Name, pool.Spec.ReservedForWorkspaces, wsName)
		}
	}
	if pool.Spec.Mode == workspacev1alpha1.ResourcePoolModeSharedDevBox {
		switch workloadKind {
		case wellknown.WorkloadDevBox, wellknown.WorkloadAICoder:
		default:
			return fmt.Errorf("resource pool %q is in SharedDevBox mode and rejects %s workloads", pool.Name, workloadKind)
		}
	}
	return nil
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
	if out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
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
