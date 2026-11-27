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

package apiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

type quotaFamilyKey struct {
	gpuModel string
	rdma     bool
}

func normalizeWorkspaceGPUModel(model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || strings.EqualFold(trimmed, wellknown.GPUModelCPU) {
		return wellknown.GPUModelCPU
	}
	return nodealloc.GPUSlug(trimmed)
}

func decodeWorkspaceObject(u *unstructured.Unstructured) (*workspacev1alpha1.Workspace, error) {
	if u == nil {
		return nil, nil
	}
	raw, err := json.Marshal(u.Object)
	if err != nil {
		return nil, api.BadRequest("encode Workspace object: "+err.Error(), "")
	}
	var ws workspacev1alpha1.Workspace
	if err := json.Unmarshal(raw, &ws); err != nil {
		return nil, api.BadRequest("invalid Workspace manifest: "+err.Error(), "")
	}
	return &ws, nil
}

// applyWorkspaceCreateDefaults ensures POST /v1/workspaces has a non-nil spec map.
func applyWorkspaceCreateDefaults(_ context.Context, _ dynamic.Interface, obj *unstructured.Unstructured) {
	if obj == nil {
		return
	}
	if _, ok := obj.Object["spec"].(map[string]any); !ok {
		obj.Object["spec"] = map[string]any{}
	}
}

// validateWorkspaceComputeQuotas validates subQueues, computeQuotas inputs, and
// performs pre-write N+1 cluster capacity validation against on-demand ResourcePools
// on Workspace create, patch, and apply operations.
func validateWorkspaceComputeQuotas(ctx context.Context, dyn dynamic.Interface, newObj, oldObj *unstructured.Unstructured) error {
	newWS, err := decodeWorkspaceObject(newObj)
	if err != nil {
		return err
	}
	if newWS == nil {
		return nil
	}
	oldWS, err := decodeWorkspaceObject(oldObj)
	if err != nil {
		return err
	}

	seenSub := map[string]bool{}
	for _, sq := range newWS.Spec.SubQueues {
		name := strings.TrimSpace(sq.Name)
		if name == "" {
			return api.BadRequest("subQueues[].name must be non-empty", "provide a valid LocalQueue name")
		}
		if name == wellknown.QueueOnDemand || name == wellknown.QueueSpot {
			return api.BadRequest(
				fmt.Sprintf("subQueues name %q is reserved for built-in workspace queues", name),
				"choose a custom subQueue name other than ondemand or spot",
			)
		}
		if seenSub[name] {
			return api.BadRequest(fmt.Sprintf("duplicate subQueues entry %q", name), "ensure each subQueue has a unique name")
		}
		seenSub[name] = true
		for fam, lim := range sq.BorrowLimitByFlavor {
			if lim < 0 {
				return api.BadRequest(
					fmt.Sprintf("subQueue %q borrowLimitByFlavor[%q] must be non-negative (got %d)", name, fam, lim),
					"use a value >= 0",
				)
			}
		}
	}

	newByFam := make(map[quotaFamilyKey]int32, len(newWS.Spec.ComputeQuotas))
	for _, cq := range newWS.Spec.ComputeQuotas {
		if cq.GuaranteedGPUs < 0 {
			return api.BadRequest(
				fmt.Sprintf("computeQuotas guaranteedGPUs must be non-negative (got %d for %q)", cq.GuaranteedGPUs, cq.GPUModel),
				"use a value >= 0 for guaranteedGPUs",
			)
		}
		if cq.BorrowLimitGPUs != nil && *cq.BorrowLimitGPUs < 0 {
			return api.BadRequest(
				fmt.Sprintf("computeQuotas borrowLimitGPUs must be non-negative (got %d for %q)", *cq.BorrowLimitGPUs, cq.GPUModel),
				"use a value >= 0 for borrowLimitGPUs",
			)
		}
		if cq.LendingLimitGPUs != nil && *cq.LendingLimitGPUs < 0 {
			return api.BadRequest(
				fmt.Sprintf("computeQuotas lendingLimitGPUs must be non-negative (got %d for %q)", *cq.LendingLimitGPUs, cq.GPUModel),
				"use a value >= 0 for lendingLimitGPUs",
			)
		}
		model := normalizeWorkspaceGPUModel(cq.GPUModel)
		key := quotaFamilyKey{gpuModel: model, rdma: cq.RDMA}
		if _, dup := newByFam[key]; dup {
			return api.BadRequest(
				fmt.Sprintf("duplicate computeQuotas entry for gpuModel=%q rdma=%v", model, cq.RDMA),
				"combine entries sharing the same (gpuModel, rdma) hardware family",
			)
		}
		newByFam[key] = cq.GuaranteedGPUs
	}

	if len(newByFam) == 0 || dyn == nil {
		return nil
	}

	oldByFam := map[quotaFamilyKey]int32{}
	if oldWS != nil {
		for _, cq := range oldWS.Spec.ComputeQuotas {
			key := quotaFamilyKey{gpuModel: normalizeWorkspaceGPUModel(cq.GPUModel), rdma: cq.RDMA}
			oldByFam[key] += cq.GuaranteedGPUs
		}
	}

	increased := make([]quotaFamilyKey, 0, len(newByFam))
	for k, newG := range newByFam {
		if newG > oldByFam[k] {
			increased = append(increased, k)
		}
	}
	if len(increased) == 0 {
		// Decreasing or keeping guaranteedGPUs is always safe even during cluster degradation.
		return nil
	}

	rpKind, err := kinds.LookupKind("resourcepool")
	if err != nil {
		return FromAPI(err)
	}
	rpList, err := dyn.Resource(kinds.GVR(&rpKind)).List(ctx, metav1.ListOptions{Limit: 1000})
	if err != nil {
		//nolint:nilerr // best-effort guard when ResourcePool discovery/list is unavailable
		return nil
	}

	flavorUsable := map[quotaFamilyKey]int32{}
	observedFamily := map[quotaFamilyKey]bool{}
	for i := range rpList.Items {
		rawRP, mErr := json.Marshal(rpList.Items[i].Object)
		if mErr != nil {
			continue
		}
		var rp workspacev1alpha1.ResourcePool
		if uErr := json.Unmarshal(rawRP, &rp); uErr != nil {
			continue
		}
		if kubeutil.EffectivePoolProvisioning(&rp.Spec) != wellknown.ProvisioningOnDemand {
			continue
		}
		gpuModel := strings.TrimSpace(rp.Spec.GPUModel)
		rdma := rp.Spec.RDMAEnabled
		if gpuModel == "" {
			if m := strings.TrimSpace(rp.Spec.NodeSelector[wellknown.LabelGPUModel]); m != "" {
				gpuModel = m
				rdma = rdma || rp.Spec.NodeSelector[wellknown.LabelNetworkRDMA] == "true"
			}
		}
		if gpuModel == "" {
			continue
		}
		hasObs := rp.Status.TotalNodes > 0 || rp.Status.HealthyNodes > 0 ||
			rp.Status.TotalGPU > 0 || rp.Status.SchedulableGPU > 0 || rp.Status.HotSpareGPU > 0
		if !hasObs {
			continue
		}
		usable := rp.Status.SchedulableGPU - rp.Status.HotSpareGPU
		if usable < 0 {
			usable = 0
		}
		key := quotaFamilyKey{gpuModel: normalizeWorkspaceGPUModel(gpuModel), rdma: rdma}
		observedFamily[key] = true
		flavorUsable[key] += usable
	}
	if len(observedFamily) == 0 {
		return nil
	}

	wsKind, err := kinds.LookupKind("workspace")
	if err != nil {
		return FromAPI(err)
	}
	wsList, err := dyn.Resource(kinds.GVR(&wsKind)).List(ctx, metav1.ListOptions{Limit: 1000})
	if err != nil {
		return FromAPI(err)
	}

	otherReserved := map[quotaFamilyKey]int32{}
	for i := range wsList.Items {
		item := &wsList.Items[i]
		if item.GetName() == newWS.Name || item.GetDeletionTimestamp() != nil {
			continue
		}
		other, decErr := decodeWorkspaceObject(item)
		if decErr != nil || other == nil {
			continue
		}
		for _, cq := range other.Spec.ComputeQuotas {
			key := quotaFamilyKey{gpuModel: normalizeWorkspaceGPUModel(cq.GPUModel), rdma: cq.RDMA}
			otherReserved[key] += cq.GuaranteedGPUs
		}
	}

	sort.Slice(increased, func(i, j int) bool {
		if increased[i].gpuModel != increased[j].gpuModel {
			return increased[i].gpuModel < increased[j].gpuModel
		}
		return !increased[i].rdma && increased[j].rdma
	})
	for _, k := range increased {
		if !observedFamily[k] {
			continue
		}
		usable := flavorUsable[k]
		newG := newByFam[k]
		others := otherReserved[k]
		if others+newG > usable {
			return &api.Error{
				Status: http.StatusConflict,
				Code:   "QUOTA_EXCEEDED",
				Message: fmt.Sprintf(
					"workspace %q requested guaranteedGPUs=%d for %s exceeds cluster usable capacity (%d usable, %d already reserved by other workspaces)",
					newWS.Name, newG, wellknown.HardwareFamilyKey(k.gpuModel, k.rdma), usable, others,
				),
				Hint: fmt.Sprintf("reduce guaranteedGPUs to at most %d, or free reserved GPUs on other workspaces", max(0, usable-others)),
			}
		}
	}
	return nil
}

// checkWorkspaceDeletable blocks non-forced deletion of workspaces that still contain active resources.
func checkWorkspaceDeletable(ctx context.Context, dyn dynamic.Interface, wsName, cliBinary string) error {
	if dyn == nil || wsName == "" {
		return nil
	}
	ns := wellknown.WorkspaceNamespace(wsName)
	var remaining []string
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		if !k.Namespaced || k.Kind == "UsageRecord" {
			continue
		}
		list, err := dyn.Resource(kinds.GVR(k)).Namespace(ns).List(ctx, metav1.ListOptions{Limit: 500})
		if err != nil {
			continue
		}
		if len(list.Items) > 0 {
			remaining = append(remaining, fmt.Sprintf("%s=%d", k.Plural, len(list.Items)))
		}
	}
	if len(remaining) == 0 {
		return nil
	}
	sort.Strings(remaining)
	return &api.Error{
		Status:  http.StatusConflict,
		Code:    "WORKSPACE_NOT_EMPTY",
		Message: fmt.Sprintf("workspace %q still contains active resources (%s)", wsName, strings.Join(remaining, ", ")),
		Hint:    fmt.Sprintf("delete those resources first, or re-run with ?force=true (`%s workspace delete %s --force`)", cliBinary, wsName),
	}
}
