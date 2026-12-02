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
	CPUString     string
	CPUMillis     int64
	Memory        string
	MemoryBytes   int64
	GPUs          int64
	GPUModel      string
	GPUMemoryGiB  int64
	RDMA          bool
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
	cpuStr := nestedQuantityString(spec, "cpu")
	cpuMillis := parseMillis(cpuStr)
	memStr := nestedQuantityString(spec, "memory")
	memBytes := parseBytes(memStr)
	gpus, _, _ := unstructured.NestedInt64(spec, "gpu")
	gpuModel, _, _ := unstructured.NestedString(spec, "gpuModel")
	if gpuModel == "" {
		gpuModel, _, _ = unstructured.NestedString(spec, "gpuType")
	}
	gpuMem, _, _ := unstructured.NestedInt64(spec, "gpuMemoryGiB")
	rdma, _, _ := unstructured.NestedBool(spec, "rdma")
	sysDisk, _, _ := unstructured.NestedInt64(spec, "systemDiskGiB")
	disp, _, _ := unstructured.NestedString(spec, "displayName")
	nsMap, _, _ := unstructured.NestedStringMap(spec, "nodeSelector")
	tolMap, _, _ := unstructured.NestedMap(spec, "toleration")
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")

	return ParsedInstanceType{
		Name:          u.GetName(),
		DisplayName:   disp,
		CPU:           cpuMillis / 1000,
		CPUString:     cpuStr,
		CPUMillis:     cpuMillis,
		Memory:        memStr,
		MemoryBytes:   memBytes,
		GPUs:          gpus,
		GPUModel:      gpuModel,
		GPUMemoryGiB:  gpuMem,
		RDMA:          rdma,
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
	rdma, found, _ := unstructured.NestedBool(spec, "rdma")
	if !found {
		rdma, _, _ = unstructured.NestedBool(spec, "rdmaEnabled")
	}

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

// poolMatchesInstanceType reports whether pool offers flavor it.
// Pools with an explicit legacy spec.instanceTypes list match by name;
// workspace v0.10+ pools without that list match GPU flavors by hardware family
// (gpuModel + rdma).
func poolMatchesInstanceType(pool *ParsedResourcePool, it *ParsedInstanceType) bool {
	if pool == nil || it == nil {
		return false
	}
	if len(pool.InstanceTypes) > 0 {
		return slices.Contains(pool.InstanceTypes, it.Name)
	}
	if it.GPUs > 0 && it.GPUModel != "" && pool.GPUModel != "" {
		return strings.EqualFold(pool.GPUModel, it.GPUModel) && pool.RDMAEnabled == it.RDMA
	}
	return false
}

// PoolsForInstanceType returns the subset of pools that offer it (by explicit
// spec.instanceTypes list or, in workspace v0.10+, by hardware family).
func PoolsForInstanceType(it *ParsedInstanceType, pools []ParsedResourcePool) ([]ParsedResourcePool, bool) {
	var matching []ParsedResourcePool
	for i := range pools {
		if poolMatchesInstanceType(&pools[i], it) {
			matching = append(matching, pools[i])
		}
	}
	return matching, len(matching) > 0
}

// ScopeToNamespace narrows the InstanceType catalog to what namespace ns may
// schedule on. When the namespace's Workspace whitelists spec.resourcePools,
// only those pools are returned (so views never name or count capacity in
// another tenant's pools) and only InstanceTypes claimed by an allowed pool,
// or by no pool at all, remain. restricted reports whether a whitelist
// applied; callers must then pass it to ProjectInstanceTypeViewScoped so
// pool-less InstanceTypes are counted on the allowed pools' nodes only.
func ScopeToNamespace(
	ns string,
	workspaces []unstructured.Unstructured,
	pools []ParsedResourcePool,
	types []ParsedInstanceType,
) (scopedPools []ParsedResourcePool, scopedTypes []ParsedInstanceType, restricted bool) {
	var allowedPools []string
	if ws := WorkspaceForNamespace(ns, workspaces); ws != nil {
		allowedPools, _, _ = unstructured.NestedStringSlice(ws.Object, "spec", "resourcePools")
	}
	if len(allowedPools) == 0 {
		return pools, types, false
	}

	allowedFlags := make([]bool, len(pools))
	for i := range pools {
		if slices.Contains(allowedPools, pools[i].Name) {
			allowedFlags[i] = true
			scopedPools = append(scopedPools, pools[i])
		}
	}

	scopedTypes = make([]ParsedInstanceType, 0, len(types))
	for i := range types {
		claimedByAny := false
		claimedByAllowed := false
		for j := range pools {
			if poolMatchesInstanceType(&pools[j], &types[i]) {
				claimedByAny = true
				if allowedFlags[j] {
					claimedByAllowed = true
				}
			}
		}
		if !claimedByAny || claimedByAllowed {
			scopedTypes = append(scopedTypes, types[i])
		}
	}
	return scopedPools, scopedTypes, true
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
	return computeSchedulableCount(it, pools, false, nodes, pods)
}

// computeSchedulableCount implements ComputeSchedulableCount. With restricted
// set, an InstanceType no pool claims is confined to the nodes of pools
// (the caller's whitelisted pools) instead of every node in the cluster.
func computeSchedulableCount(
	it *ParsedInstanceType,
	pools []ParsedResourcePool,
	restricted bool,
	nodes []unstructured.Unstructured,
	pods []unstructured.Unstructured,
) int {
	if it == nil {
		return 0
	}
	matchingPools, hasPoolRestriction := PoolsForInstanceType(it, pools)
	if !hasPoolRestriction && restricted {
		matchingPools, hasPoolRestriction = pools, true
	}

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
	needCPU := it.CPUMillis
	if needCPU <= 0 && it.CPU > 0 {
		needCPU = it.CPU * 1000
	}
	if needCPU > 0 {
		c := int(availCPUMillis / needCPU)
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

func nestedQuantityString(obj map[string]any, field string) string {
	raw, ok := obj[field]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return ""
	}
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
	return ProjectInstanceTypeViewScoped(it, pools, false, nodes, pods)
}

// ProjectInstanceTypeViewScoped builds the DTO from the pools ScopeToNamespace
// returned; restricted is its third result.
func ProjectInstanceTypeViewScoped(
	it *ParsedInstanceType,
	pools []ParsedResourcePool,
	restricted bool,
	nodes []unstructured.Unstructured,
	pods []unstructured.Unstructured,
) domainv1.InstanceTypeView {
	matchingPools, _ := PoolsForInstanceType(it, pools)
	poolNames := make([]string, 0, len(matchingPools))
	for i := range matchingPools {
		poolNames = append(poolNames, matchingPools[i].Name)
	}
	cpuStr := it.CPUString
	if cpuStr == "" {
		cpuStr = strconv.FormatInt(it.CPU, 10)
	}
	return domainv1.InstanceTypeView{
		Name:             it.Name,
		DisplayName:      it.DisplayName,
		CPU:              cpuStr,
		Memory:           it.Memory,
		GPUs:             int(it.GPUs),
		GPUModel:         it.GPUModel,
		GPUMemoryGiB:     int(it.GPUMemoryGiB),
		RDMA:             it.RDMA,
		SystemDiskGiB:    int(it.SystemDiskGiB),
		ResourcePools:    poolNames,
		SchedulableCount: computeSchedulableCount(it, pools, restricted, nodes, pods),
		Phase:            it.Phase,
	}
}
