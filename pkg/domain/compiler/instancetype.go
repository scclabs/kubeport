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

package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// ParsedInstanceType represents a parsed workspace.scclabs.dev/v1alpha1 InstanceType.
type ParsedInstanceType struct {
	Name          string
	DisplayName   string
	CPU           int64
	Memory        string
	MemoryBytes   int64
	GPUs          int64
	GPUModel      string
	GPUMemoryGiB  int64
	RDMA          bool
	SharedMemory  string
	SystemDiskGiB int64
	NodeSelector  map[string]string
	Toleration    map[string]any
	Phase         string
}

// ParsedResourcePool represents a parsed workspace.scclabs.dev/v1alpha1 ResourcePool.
type ParsedResourcePool struct {
	Name          string
	InstanceTypes []string
	NodeSelector  map[string]string
	Taints        []map[string]any
	GPUModel      string
	RDMAEnabled   bool
	NodeSlots     []NodeSlotSnapshot
}

// NodeSlotSnapshot mirrors ResourcePool.status.nodeSlots items as a fallback
// when core/v1 Nodes are unavailable.
type NodeSlotSnapshot struct {
	Node          string
	FreeCPU       int64
	FreeMemoryGiB int64
	FreeGPU       int64
}

// ParseInstanceType extracts typed compute and scheduling metadata from an InstanceType CR.
func ParseInstanceType(u *unstructured.Unstructured) (ParsedInstanceType, error) {
	if u == nil {
		return ParsedInstanceType{}, fmt.Errorf("instanceType is nil")
	}
	spec, _, _ := unstructured.NestedMap(u.Object, "spec")
	cpu, _, _ := unstructured.NestedInt64(spec, "cpu")
	memStr, _, _ := unstructured.NestedString(spec, "memory")
	var memBytes int64
	if q, err := resource.ParseQuantity(memStr); err == nil {
		memBytes = q.Value()
	}
	gpus, _, _ := unstructured.NestedInt64(spec, "gpu")
	gpuType, _, _ := unstructured.NestedString(spec, "gpuType")
	gpuMem, _, _ := unstructured.NestedInt64(spec, "gpuMemoryGiB")
	rdma, _, _ := unstructured.NestedBool(spec, "rdma")
	shm, _, _ := unstructured.NestedString(spec, "sharedMemory")
	sysDisk, _, _ := unstructured.NestedInt64(spec, "systemDiskGiB")
	disp, _, _ := unstructured.NestedString(spec, "displayName")
	nsMap, _, _ := unstructured.NestedStringMap(spec, "nodeSelector")
	tolMap, _, _ := unstructured.NestedMap(spec, "toleration")
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")

	return ParsedInstanceType{
		Name:          u.GetName(),
		DisplayName:   disp,
		CPU:           cpu,
		Memory:        memStr,
		MemoryBytes:   memBytes,
		GPUs:          gpus,
		GPUModel:      gpuType,
		GPUMemoryGiB:  gpuMem,
		RDMA:          rdma,
		SharedMemory:  shm,
		SystemDiskGiB: sysDisk,
		NodeSelector:  nsMap,
		Toleration:    tolMap,
		Phase:         phase,
	}, nil
}

// ParseResourcePool extracts scheduling selectors and slot snapshots from a ResourcePool CR.
func ParseResourcePool(u *unstructured.Unstructured) ParsedResourcePool {
	if u == nil {
		return ParsedResourcePool{}
	}
	spec, _, _ := unstructured.NestedMap(u.Object, "spec")
	its, _, _ := unstructured.NestedStringSlice(spec, "instanceTypes")
	nsMap, _, _ := unstructured.NestedStringMap(spec, "nodeSelector")
	gpuModel, _, _ := unstructured.NestedString(spec, "gpuModel")
	rdma, _, _ := unstructured.NestedBool(spec, "rdmaEnabled")

	var taints []map[string]any
	if rawTaints, ok, _ := unstructured.NestedSlice(spec, "taints"); ok {
		for _, rt := range rawTaints {
			if m, ok := rt.(map[string]any); ok {
				taints = append(taints, m)
			}
		}
	}

	var slots []NodeSlotSnapshot
	if rawSlots, ok, _ := unstructured.NestedSlice(u.Object, "status", "nodeSlots"); ok {
		for _, rs := range rawSlots {
			m, ok := rs.(map[string]any)
			if !ok {
				continue
			}
			nodeName, _ := m["node"].(string)
			fCPU, _, _ := unstructured.NestedInt64(m, "freeCPU")
			fMem, _, _ := unstructured.NestedInt64(m, "freeMemoryGiB")
			fGPU, _, _ := unstructured.NestedInt64(m, "freeGPU")
			slots = append(slots, NodeSlotSnapshot{
				Node:          nodeName,
				FreeCPU:       fCPU,
				FreeMemoryGiB: fMem,
				FreeGPU:       fGPU,
			})
		}
	}

	return ParsedResourcePool{
		Name:          u.GetName(),
		InstanceTypes: its,
		NodeSelector:  nsMap,
		Taints:        taints,
		GPUModel:      gpuModel,
		RDMAEnabled:   rdma,
		NodeSlots:     slots,
	}
}

// PoolsForInstanceType returns the subset of pools that explicitly list itName
// (or all pools matching nothing if none explicitly reference itName).
func PoolsForInstanceType(itName string, pools []ParsedResourcePool) ([]ParsedResourcePool, bool) {
	var matching []ParsedResourcePool
	for i := range pools {
		if slices.Contains(pools[i].InstanceTypes, itName) {
			matching = append(matching, pools[i])
		}
	}
	return matching, len(matching) > 0
}

// FilterInstanceTypesForNamespace filters instance types against a namespace's
// Workspace CR resourcePools whitelist when present.
func FilterInstanceTypesForNamespace(
	ns string,
	workspaces []unstructured.Unstructured,
	pools []ParsedResourcePool,
	types []ParsedInstanceType,
) []ParsedInstanceType {
	var allowedPools []string
	for i := range workspaces {
		ws := &workspaces[i]
		statusNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace")
		specNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace")
		if statusNS == ns || specNS == ns || ws.GetName() == ns {
			allowedPools, _, _ = unstructured.NestedStringSlice(ws.Object, "spec", "resourcePools")
			break
		}
	}
	if len(allowedPools) == 0 {
		return types
	}

	allowedSet := map[string]bool{}
	for _, p := range allowedPools {
		allowedSet[p] = true
	}

	// Build map of instanceType -> whether any pool claims it, and whether an allowed pool claims it.
	claimedByAny := map[string]bool{}
	claimedByAllowed := map[string]bool{}
	for i := range pools {
		for _, itName := range pools[i].InstanceTypes {
			claimedByAny[itName] = true
			if allowedSet[pools[i].Name] {
				claimedByAllowed[itName] = true
			}
		}
	}

	out := make([]ParsedInstanceType, 0, len(types))
	for i := range types {
		it := types[i]
		if !claimedByAny[it.Name] || claimedByAllowed[it.Name] {
			out = append(out, it)
		}
	}
	return out
}

// ComputeSchedulableCount computes exact per-node schedulable slot capacity
// across Ready, schedulable nodes minus active Pod requests, honoring
// InstanceType and ResourcePool selectors (accurate under multi-GPU fragmentation).
func ComputeSchedulableCount(
	it *ParsedInstanceType,
	pools []ParsedResourcePool,
	nodes []unstructured.Unstructured,
	pods []unstructured.Unstructured,
) int {
	if it == nil {
		return 0
	}
	matchingPools, hasPoolRestriction := PoolsForInstanceType(it.Name, pools)

	if len(nodes) == 0 {
		return fallbackSlotsCount(it, matchingPools)
	}

	usedCPU, usedMem, usedGPU := sumAllocatedPerNode(pods)
	totalSlots := 0

	for i := range nodes {
		node := &nodes[i]
		if !isNodeReadyAndSchedulable(node) {
			continue
		}
		labels := node.GetLabels()
		if !labelsMatchSelector(labels, it.NodeSelector) {
			continue
		}
		if hasPoolRestriction && !matchesAnyPoolSelector(labels, matchingPools) {
			continue
		}

		allocMap, _, _ := unstructured.NestedStringMap(node.Object, "status", "allocatable")
		availCPU := parseMillis(allocMap["cpu"]) - usedCPU[node.GetName()]
		availMem := parseBytes(allocMap["memory"]) - usedMem[node.GetName()]
		availGPU := parseInt(allocMap["nvidia.com/gpu"]) - usedGPU[node.GetName()]

		slots := fitOnNode(it, availCPU, availMem, availGPU)
		totalSlots += slots
	}
	return totalSlots
}

func fallbackSlotsCount(it *ParsedInstanceType, pools []ParsedResourcePool) int {
	seenNodes := map[string]bool{}
	total := 0
	for i := range pools {
		for _, slot := range pools[i].NodeSlots {
			if seenNodes[slot.Node] {
				continue
			}
			seenNodes[slot.Node] = true
			total += fitOnNode(it, slot.FreeCPU*1000, slot.FreeMemoryGiB*(1024*1024*1024), slot.FreeGPU)
		}
	}
	return total
}

func fitOnNode(it *ParsedInstanceType, availCPUMillis, availMemBytes, availGPUs int64) int {
	if availCPUMillis <= 0 || availMemBytes <= 0 {
		return 0
	}
	best := int(^uint(0) >> 1) // max int
	if it.CPU > 0 {
		need := it.CPU * 1000
		c := int(availCPUMillis / need)
		if c < best {
			best = c
		}
	}
	if it.MemoryBytes > 0 {
		c := int(availMemBytes / it.MemoryBytes)
		if c < best {
			best = c
		}
	}
	if it.GPUs > 0 {
		if availGPUs <= 0 {
			return 0
		}
		c := int(availGPUs / it.GPUs)
		if c < best {
			best = c
		}
	}
	if best == int(^uint(0)>>1) || best < 0 {
		return 0
	}
	return best
}

func isNodeReadyAndSchedulable(node *unstructured.Unstructured) bool {
	if unsched, _, _ := unstructured.NestedBool(node.Object, "spec", "unschedulable"); unsched {
		return false
	}
	conds, ok, _ := unstructured.NestedSlice(node.Object, "status", "conditions")
	if !ok {
		return false
	}
	for _, rc := range conds {
		m, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "Ready" {
			return m["status"] == "True"
		}
	}
	return false
}

func labelsMatchSelector(labels, selector map[string]string) bool {
	if len(selector) == 0 {
		return true
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func matchesAnyPoolSelector(labels map[string]string, pools []ParsedResourcePool) bool {
	for i := range pools {
		if labelsMatchSelector(labels, pools[i].NodeSelector) {
			return true
		}
	}
	return false
}

func sumAllocatedPerNode(pods []unstructured.Unstructured) (cpuMillis, memBytes, gpus map[string]int64) {
	cpuMillis = map[string]int64{}
	memBytes = map[string]int64{}
	gpus = map[string]int64{}

	for i := range pods {
		p := &pods[i]
		nodeName, _, _ := unstructured.NestedString(p.Object, "spec", "nodeName")
		if nodeName == "" {
			continue
		}
		phase, _, _ := unstructured.NestedString(p.Object, "status", "phase")
		if phase == "Succeeded" || phase == "Failed" {
			continue
		}
		var podCPU, podMem, podGPU int64
		containers, _, _ := unstructured.NestedSlice(p.Object, "spec", "containers")
		for _, rc := range containers {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			req, _, _ := unstructured.NestedStringMap(cm, "resources", "requests")
			podCPU += parseMillis(req["cpu"])
			podMem += parseBytes(req["memory"])
			podGPU += parseInt(req["nvidia.com/gpu"])
		}
		initContainers, _, _ := unstructured.NestedSlice(p.Object, "spec", "initContainers")
		for _, rc := range initContainers {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			req, _, _ := unstructured.NestedStringMap(cm, "resources", "requests")
			if c := parseMillis(req["cpu"]); c > podCPU {
				podCPU = c
			}
			if m := parseBytes(req["memory"]); m > podMem {
				podMem = m
			}
			if g := parseInt(req["nvidia.com/gpu"]); g > podGPU {
				podGPU = g
			}
		}
		cpuMillis[nodeName] += podCPU
		memBytes[nodeName] += podMem
		gpus[nodeName] += podGPU
	}
	return cpuMillis, memBytes, gpus
}

func parseMillis(raw string) int64 {
	if strings.TrimSpace(raw) == "" {
		return 0
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return 0
	}
	return q.MilliValue()
}

func parseBytes(raw string) int64 {
	if strings.TrimSpace(raw) == "" {
		return 0
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return 0
	}
	return q.Value()
}

func parseInt(raw string) int64 {
	if strings.TrimSpace(raw) == "" {
		return 0
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return 0
	}
	return q.Value()
}

// ProjectInstanceTypeView builds the public DTO for one InstanceType.
func ProjectInstanceTypeView(
	it *ParsedInstanceType,
	pools []ParsedResourcePool,
	nodes []unstructured.Unstructured,
	pods []unstructured.Unstructured,
) domainv1.InstanceTypeView {
	matchingPools, _ := PoolsForInstanceType(it.Name, pools)
	poolNames := make([]string, 0, len(matchingPools))
	for i := range matchingPools {
		poolNames = append(poolNames, matchingPools[i].Name)
	}
	return domainv1.InstanceTypeView{
		Name:             it.Name,
		DisplayName:      it.DisplayName,
		CPU:              strconv.FormatInt(it.CPU, 10),
		Memory:           it.Memory,
		GPUs:             int(it.GPUs),
		GPUModel:         it.GPUModel,
		GPUMemoryGiB:     int(it.GPUMemoryGiB),
		RDMA:             it.RDMA,
		SharedMemory:     it.SharedMemory,
		SystemDiskGiB:    int(it.SystemDiskGiB),
		ResourcePools:    poolNames,
		SchedulableCount: ComputeSchedulableCount(it, pools, nodes, pods),
		Phase:            it.Phase,
	}
}

// MergeInstanceTypeScheduling merges InstanceType and optional ResourcePool
// nodeSelector and tolerations into clean Kubernetes scheduling maps.
func MergeInstanceTypeScheduling(it *ParsedInstanceType, pool *ParsedResourcePool) (nodeSelector map[string]string, tolerations []map[string]any) {
	if pool != nil && len(pool.NodeSelector) > 0 {
		if nodeSelector == nil {
			nodeSelector = map[string]string{}
		}
		maps.Copy(nodeSelector, pool.NodeSelector)
	}
	if it != nil && len(it.NodeSelector) > 0 {
		if nodeSelector == nil {
			nodeSelector = map[string]string{}
		}
		maps.Copy(nodeSelector, it.NodeSelector)
	}
	if it != nil && len(it.Toleration) > 0 {
		tol := maps.Clone(it.Toleration)
		tolerations = append(tolerations, tol)
	}
	if pool != nil {
		for _, t := range pool.Taints {
			key, _ := t["key"].(string)
			if key == "" {
				continue
			}
			entry := map[string]any{
				"key":      key,
				"operator": "Equal",
			}
			if val, ok := t["value"].(string); ok && val != "" {
				entry["value"] = val
			} else {
				entry["operator"] = "Exists"
			}
			if eff, ok := t["effect"].(string); ok && eff != "" {
				entry["effect"] = eff
			}
			tolerations = append(tolerations, entry)
		}
	}
	return nodeSelector, tolerations
}
