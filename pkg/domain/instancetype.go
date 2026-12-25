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

package domain

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	Phase         string
}

// ParsedResourcePool represents a parsed workspace.scclabs.dev/v1alpha1 ResourcePool.
// Slot availability is sourced directly from ResourcePool.status.nodeSlots
// maintained by the workspace operator — kp-apiserver never watches core/v1 Nodes.
type ParsedResourcePool struct {
	Name          string
	InstanceTypes []string
	GPUModel      string
	RDMAEnabled   bool
	NodeSlots     []NodeSlotSnapshot
}

// NodeSlotSnapshot mirrors ResourcePool.status.nodeSlots items published by the
// workspace operator.
type NodeSlotSnapshot struct {
	Node          string
	FreeCPU       int64
	FreeMemoryGiB int64
	FreeGPU       int64
}

// ParseInstanceType extracts typed compute metadata from an InstanceType CR.
func ParseInstanceType(u *unstructured.Unstructured) (ParsedInstanceType, error) {
	if u == nil {
		return ParsedInstanceType{}, fmt.Errorf("instanceType is nil")
	}
	spec, _ := u.Object["spec"].(map[string]any)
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
	var rdma bool
	if rdmaMap, ok := spec["rdma"].(map[string]any); ok && len(rdmaMap) > 0 {
		rdma = true
	} else {
		rdma, _, _ = unstructured.NestedBool(spec, "rdma")
	}
	sysDisk, _, _ := unstructured.NestedInt64(spec, "systemDiskGiB")
	disp, _, _ := unstructured.NestedString(spec, "displayName")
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
		Phase:         phase,
	}, nil
}

// ParseResourcePool extracts pool membership and operator-projected slot
// snapshots from a ResourcePool CR.
func ParseResourcePool(u *unstructured.Unstructured) ParsedResourcePool {
	if u == nil {
		return ParsedResourcePool{}
	}
	spec, _ := u.Object["spec"].(map[string]any)
	its, _, _ := unstructured.NestedStringSlice(spec, "instanceTypes")
	gpuModel, _, _ := unstructured.NestedString(spec, "gpuModel")
	rdma, found, _ := unstructured.NestedBool(spec, "rdma")
	if !found {
		rdma, _, _ = unstructured.NestedBool(spec, "rdmaEnabled")
	}

	var slots []NodeSlotSnapshot
	if status, ok := u.Object["status"].(map[string]any); ok {
		if rawSlots, ok := status["nodeSlots"].([]any); ok && len(rawSlots) > 0 {
			slots = make([]NodeSlotSnapshot, 0, len(rawSlots))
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
	}

	return ParsedResourcePool{
		Name:          u.GetName(),
		InstanceTypes: its,
		GPUModel:      gpuModel,
		RDMAEnabled:   rdma,
		NodeSlots:     slots,
	}
}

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

// PoolsForInstanceType returns the subset of pools that offer it.
func PoolsForInstanceType(it *ParsedInstanceType, pools []ParsedResourcePool) ([]ParsedResourcePool, bool) {
	var matching []ParsedResourcePool
	for i := range pools {
		if poolMatchesInstanceType(&pools[i], it) {
			matching = append(matching, pools[i])
		}
	}
	return matching, len(matching) > 0
}

// ScopeToAllowedPools narrows the InstanceType catalog to an explicit Workspace
// resourcePools allowlist in O(P * T) without scanning Workspace CRs.
func ScopeToAllowedPools(
	allowedPools []string,
	pools []ParsedResourcePool,
	types []ParsedInstanceType,
) (scopedPools []ParsedResourcePool, scopedTypes []ParsedInstanceType, restricted bool) {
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

// ScopeToNamespace narrows the InstanceType catalog using a Workspace slice.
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
	return ScopeToAllowedPools(allowedPools, pools, types)
}

// ComputeSchedulableCount evaluates fragmentation-aware schedulable slot
// capacity for it from ResourcePool.status.nodeSlots snapshots.
func ComputeSchedulableCount(it *ParsedInstanceType, pools []ParsedResourcePool, restricted bool) int {
	if it == nil {
		return 0
	}
	matchingPools, hasPoolRestriction := PoolsForInstanceType(it, pools)
	if !hasPoolRestriction {
		// Unclaimed CPU/general flavors count across visible pools.
		matchingPools = pools
	}
	return slotsFromPools(it, matchingPools)
}

func slotsFromPools(it *ParsedInstanceType, pools []ParsedResourcePool) int {
	if len(pools) == 0 {
		return 0
	}
	if len(pools) == 1 {
		total := 0
		slots := pools[0].NodeSlots
		for i := range slots {
			total += fitOnNode(it, slots[i].FreeCPU*1000, slots[i].FreeMemoryGiB*(1024*1024*1024), slots[i].FreeGPU)
		}
		return total
	}
	seenNodes := make(map[string]bool, len(pools)*8)
	total := 0
	for i := range pools {
		for _, slot := range pools[i].NodeSlots {
			if slot.Node != "" {
				if seenNodes[slot.Node] {
					continue
				}
				seenNodes[slot.Node] = true
			}
			total += fitOnNode(it, slot.FreeCPU*1000, slot.FreeMemoryGiB*(1024*1024*1024), slot.FreeGPU)
		}
	}
	return total
}

func fitOnNode(it *ParsedInstanceType, availCPUMillis, availMemBytes, availGPUs int64) int {
	if availCPUMillis <= 0 || availMemBytes <= 0 {
		return 0
	}
	best := int(^uint(0) >> 1)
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

func nestedQuantityString(obj map[string]any, field string) string {
	if obj == nil {
		return ""
	}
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
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if n, ok := parseSimplePositiveInt(raw); ok {
		return n * 1000
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return 0
	}
	return q.MilliValue()
}

func parseBytes(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if n, ok := parseSimplePositiveInt(raw); ok {
		return n
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return 0
	}
	return q.Value()
}

func parseSimplePositiveInt(s string) (int64, bool) {
	if s == "" || len(s) > 15 {
		return 0, false
	}
	var n int64
	for i := range len(s) {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// ProjectInstanceTypeView builds the public DTO for one InstanceType using
// ResourcePool.status.nodeSlots snapshots.
func ProjectInstanceTypeView(it *ParsedInstanceType, pools []ParsedResourcePool, restricted bool) InstanceTypeView {
	var poolNames []string
	for i := range pools {
		if poolMatchesInstanceType(&pools[i], it) {
			poolNames = append(poolNames, pools[i].Name)
		}
	}
	cpuStr := it.CPUString
	if cpuStr == "" {
		cpuStr = strconv.FormatInt(it.CPU, 10)
	}
	return InstanceTypeView{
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
		SchedulableCount: ComputeSchedulableCount(it, pools, restricted),
		Phase:            it.Phase,
	}
}
