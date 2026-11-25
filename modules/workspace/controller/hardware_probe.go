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
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// NodeHardwareProbeReconciler watches cluster Nodes directly so InstanceType
// CRDs are synthesized automatically from hardware capabilities even when no
// ResourcePool has been created yet.
type NodeHardwareProbeReconciler struct {
	client.Client
}

// SetupWithManager registers the node-level hardware probe controller.
func (r *NodeHardwareProbeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Node{}).
		Named("instancetype-hardware-probe").
		Complete(r)
}

// Reconcile ensures sliced InstanceType CRDs, platform PriorityClasses, and
// homogeneous auto-managed elastic ResourcePools exist for the reconciled Node.
func (r *NodeHardwareProbeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var node corev1.Node
	if err := r.Get(ctx, req.NamespacedName, &node); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	err := errors.Join(
		ensurePlatformPriorityClasses(ctx, r.Client),
		ensureHardwareInstanceTypes(ctx, r.Client, []*corev1.Node{&node}),
		ensureAutoElasticPoolForNode(ctx, r.Client, &node),
	)
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func ensurePlatformPriorityClasses(ctx context.Context, c client.Client) error {
	if !c.Scheme().Recognizes(schedulingv1.SchemeGroupVersion.WithKind("PriorityClass")) {
		return nil
	}
	never := corev1.PreemptNever
	lower := corev1.PreemptLowerPriority
	classes := []schedulingv1.PriorityClass{
		{
			ObjectMeta:       metav1.ObjectMeta{Name: wellknown.PriorityInferHigh},
			Value:            10000,
			PreemptionPolicy: &lower,
			Description:      "High priority for online InferService serving workloads.",
		},
		{
			ObjectMeta:       metav1.ObjectMeta{Name: wellknown.PriorityDevBox},
			Value:            5000,
			PreemptionPolicy: &lower,
			Description:      "Standard priority for interactive DevBox workloads.",
		},
		{
			ObjectMeta:       metav1.ObjectMeta{Name: wellknown.PriorityTrain},
			Value:            1000,
			PreemptionPolicy: &lower,
			Description:      "Standard priority for regular TrainJob workloads.",
		},
		{
			ObjectMeta:       metav1.ObjectMeta{Name: wellknown.PrioritySpotOpportunistic},
			Value:            -1000,
			PreemptionPolicy: &never,
			Description:      "Opportunistic preemptible priority for Spot batch jobs; yields to all regular workloads and never preempts others.",
		},
	}
	var errs []error
	for i := range classes {
		var existing schedulingv1.PriorityClass
		err := c.Get(ctx, client.ObjectKey{Name: classes[i].Name}, &existing)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("get priorityclass %s: %w", classes[i].Name, err))
			continue
		}
		if err := c.Create(ctx, &classes[i]); err != nil && !apierrors.IsAlreadyExists(err) {
			errs = append(errs, fmt.Errorf("create priorityclass %s: %w", classes[i].Name, err))
		}
	}
	return errors.Join(errs...)
}

func ensureAutoElasticPoolForNode(ctx context.Context, c client.Client, node *corev1.Node) error {
	if node == nil {
		return nil
	}
	var pools workspacev1alpha1.ResourcePoolList
	if err := c.List(ctx, &pools); err != nil {
		return fmt.Errorf("list resourcepools: %w", err)
	}
	if !isNodeEligibleForAutoPool(node, pools.Items) {
		if node.Labels[wellknown.LabelAutoPool] != "" {
			orig := node.DeepCopy()
			delete(node.Labels, wellknown.LabelAutoPool)
			if err := c.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
				return fmt.Errorf("remove auto-pool label from node %s: %w", node.Name, err)
			}
		}
		return nil
	}

	poolName, displayName, rdma := autoElasticPoolIdentity(node)
	if node.Labels[wellknown.LabelAutoPool] != poolName {
		orig := node.DeepCopy()
		if node.Labels == nil {
			node.Labels = map[string]string{}
		}
		node.Labels[wellknown.LabelAutoPool] = poolName
		if err := c.Patch(ctx, node, client.MergeFrom(orig)); err != nil {
			return fmt.Errorf("label node %s for auto pool %s: %w", node.Name, poolName, err)
		}
	}

	sliceSpecs := instanceTypesForNode(node)
	sliceNames := make([]string, 0, len(sliceSpecs))
	for _, it := range sliceSpecs {
		sliceNames = append(sliceNames, it.Name)
	}

	var existing workspacev1alpha1.ResourcePool
	err := c.Get(ctx, client.ObjectKey{Name: poolName}, &existing)
	if apierrors.IsNotFound(err) {
		rp := &workspacev1alpha1.ResourcePool{
			ObjectMeta: metav1.ObjectMeta{
				Name: poolName,
				Annotations: map[string]string{
					wellknown.AnnotationAutoManaged: "true",
				},
			},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				DisplayName:   displayName,
				Mode:          workspacev1alpha1.ResourcePoolModeDedicated,
				BillingMode:   wellknown.BillingElastic,
				RDMAEnabled:   rdma,
				NodeSelector:  map[string]string{wellknown.LabelAutoPool: poolName},
				InstanceTypes: sliceNames,
			},
		}
		if err := c.Create(ctx, rp); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create auto resourcepool %s: %w", poolName, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get auto resourcepool %s: %w", poolName, err)
	}
	if existing.Annotations[wellknown.AnnotationAutoManaged] != "true" {
		return nil
	}

	base := existing.DeepCopy()
	changed := false
	for _, name := range sliceNames {
		if !slices.Contains(existing.Spec.InstanceTypes, name) {
			existing.Spec.InstanceTypes = append(existing.Spec.InstanceTypes, name)
			changed = true
		}
	}
	if changed {
		if err := c.Patch(ctx, &existing, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("patch auto resourcepool %s: %w", poolName, err)
		}
	}
	return nil
}

func isNodeEligibleForAutoPool(node *corev1.Node, pools []workspacev1alpha1.ResourcePool) bool {
	if node == nil || !node.DeletionTimestamp.IsZero() {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/control-plane"]; ok {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/master"]; ok {
		return false
	}
	if node.Labels[wellknown.LabelNodePool] != "" || node.Labels[wellknown.TaintDedicatedPool] != "" {
		return false
	}
	for _, t := range node.Spec.Taints {
		if t.Effect != corev1.TaintEffectNoSchedule && t.Effect != corev1.TaintEffectNoExecute {
			continue
		}
		if t.Key == kubeutil.ResourceNVIDIA || strings.HasPrefix(t.Key, "node.kubernetes.io/") {
			continue
		}
		return false
	}
	for i := range pools {
		rp := &pools[i]
		if rp.Annotations[wellknown.AnnotationAutoManaged] == "true" || len(rp.Spec.NodeSelector) == 0 {
			continue
		}
		if labels.SelectorFromSet(rp.Spec.NodeSelector).Matches(labels.Set(node.Labels)) {
			return false
		}
	}
	return true
}

func autoElasticPoolIdentity(node *corev1.Node) (poolName, displayName string, rdma bool) {
	rdma = nodeHasRDMA(node)
	gpuCount := nodeGPUCount(node)
	if gpuCount <= 0 {
		return "elastic-cpu", "公共弹性池 (CPU)", false
	}
	gpuModel := firstNodeLabel(node.Labels,
		"nvidia.com/gpu.product",
		"gpu.nvidia.com/model",
		"accelerator",
		"kubeport.scclabs.dev/gpu-type",
	)
	slug := gpuModelSlug(gpuModel)
	displayModel := gpuModel
	if displayModel == "" {
		displayModel = strings.ToUpper(slug)
	}
	if rdma {
		return "elastic-" + slug + "-rdma", fmt.Sprintf("公共弹性池 (%s RDMA)", displayModel), true
	}
	return "elastic-" + slug, fmt.Sprintf("公共弹性池 (%s)", displayModel), false
}

func nodeHasRDMA(node *corev1.Node) bool {
	if node == nil {
		return false
	}
	if node.Labels["kubeport.scclabs.dev/rdma"] == "true" || node.Labels["feature.node.kubernetes.io/network-rdma.available"] == "true" {
		return true
	}
	key := corev1.ResourceName(kubeutil.ResourceRDMA)
	if q, ok := node.Status.Allocatable[key]; ok && q.Value() > 0 {
		return true
	}
	if q, ok := node.Status.Capacity[key]; ok && q.Value() > 0 {
		return true
	}
	return false
}

// ensureHardwareInstanceTypes probes the given nodes' physical hardware and
// creates missing sliced InstanceType CRDs (marking the whole-node maximum
// flavor with IsResourceSpec=true). Existing InstanceTypes are never
// overwritten so manual administrator adjustments are always preserved.
func ensureHardwareInstanceTypes(ctx context.Context, c client.Client, nodes []*corev1.Node) error {
	candidates := synthesizeInstanceTypesFromNodes(nodes)
	var errs []error
	for _, it := range candidates {
		var existing workspacev1alpha1.InstanceType
		err := c.Get(ctx, client.ObjectKey{Name: it.Name}, &existing)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("get instancetype %s: %w", it.Name, err))
			continue
		}
		if err := c.Create(ctx, it); err != nil && !apierrors.IsAlreadyExists(err) {
			errs = append(errs, fmt.Errorf("create instancetype %s: %w", it.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (r *ResourcePoolReconciler) ensureHardwareInstanceTypes(ctx context.Context, nodes []*corev1.Node) error {
	return ensureHardwareInstanceTypes(ctx, r.Client, nodes)
}

// synthesizeInstanceTypesFromNodes derives standard sliced InstanceType specs
// from live node hardware, marking the maximum whole-node flavor as
// IsResourceSpec=true for ResourcePool governance.
func synthesizeInstanceTypesFromNodes(nodes []*corev1.Node) []*workspacev1alpha1.InstanceType {
	if len(nodes) == 0 {
		return nil
	}
	byName := map[string]*workspacev1alpha1.InstanceType{}
	for _, node := range nodes {
		for _, it := range instanceTypesForNode(node) {
			if _, exists := byName[it.Name]; !exists {
				byName[it.Name] = it
			}
		}
	}
	out := make([]*workspacev1alpha1.InstanceType, 0, len(byName))
	for _, it := range byName {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b *workspacev1alpha1.InstanceType) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func nodeResourceQuantity(node *corev1.Node, name corev1.ResourceName) int64 {
	if q, ok := node.Status.Allocatable[name]; ok && q.Value() > 0 {
		return q.Value()
	}
	if q, ok := node.Status.Capacity[name]; ok && q.Value() > 0 {
		return q.Value()
	}
	return 0
}

func instanceTypesForNode(node *corev1.Node) []*workspacev1alpha1.InstanceType {
	if node == nil {
		return nil
	}
	cpuCores := int32(nodeResourceQuantity(node, corev1.ResourceCPU))
	if cpuCores < 1 {
		cpuCores = 1
	}
	memGiB := int32(nodeResourceQuantity(node, corev1.ResourceMemory) / (1 << 30))
	if memGiB < 1 {
		memGiB = 1
	}
	gpuCount := nodeGPUCount(node)

	if gpuCount > 0 {
		gpuModel := firstNodeLabel(node.Labels,
			"nvidia.com/gpu.product",
			"gpu.nvidia.com/model",
			"accelerator",
			"kubeport.scclabs.dev/gpu-type",
		)
		slug := gpuModelSlug(gpuModel)
		gpuSlices := gpuSliceCounts(gpuCount)
		out := make([]*workspacev1alpha1.InstanceType, 0, len(gpuSlices))
		for _, n := range gpuSlices {
			g := n
			sliceCPU := max(cpuCores*n/gpuCount, 1)
			sliceMem := max(memGiB*n/gpuCount, 1)
			displayModel := gpuModel
			if displayModel == "" {
				displayModel = strings.ToUpper(slug)
			}
			out = append(out, &workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{
					Name: fmt.Sprintf("gpu-%s-%dx", slug, n),
					Annotations: map[string]string{
						wellknown.AnnotationAutoManaged: "true",
					},
				},
				Spec: workspacev1alpha1.InstanceTypeSpec{
					DisplayName:    fmt.Sprintf("%d×%s (%dC / %dGi)", n, displayModel, sliceCPU, sliceMem),
					CPU:            sliceCPU,
					Memory:         fmt.Sprintf("%dGi", sliceMem),
					GPU:            &g,
					GPUType:        gpuModel,
					IsResourceSpec: n == gpuCount,
				},
			})
		}
		return out
	}

	// CPU-only node: synthesize power-of-two slices up to the node's CPU capacity.
	cpuSlices := cpuSliceCounts(cpuCores)
	out := make([]*workspacev1alpha1.InstanceType, 0, len(cpuSlices))
	for _, c := range cpuSlices {
		sliceMem := max(memGiB*c/cpuCores, 1)
		out = append(out, &workspacev1alpha1.InstanceType{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("cpu-%dc%dg", c, sliceMem),
				Annotations: map[string]string{
					wellknown.AnnotationAutoManaged: "true",
				},
			},
			Spec: workspacev1alpha1.InstanceTypeSpec{
				DisplayName:    fmt.Sprintf("CPU %dC / %dGi", c, sliceMem),
				CPU:            c,
				Memory:         fmt.Sprintf("%dGi", sliceMem),
				IsResourceSpec: c == cpuSlices[len(cpuSlices)-1],
			},
		})
	}
	return out
}

func gpuSliceCounts(maxGPU int32) []int32 {
	out := make([]int32, 0, 4)
	for n := int32(1); n < maxGPU; n *= 2 {
		out = append(out, n)
	}
	out = append(out, maxGPU)
	return out
}

func cpuSliceCounts(maxCPU int32) []int32 {
	presets := []int32{2, 4, 8, 16, 32, 64}
	out := make([]int32, 0, 4)
	for _, c := range presets {
		if c < maxCPU {
			out = append(out, c)
		}
	}
	if len(out) == 0 || out[len(out)-1] != maxCPU {
		out = append(out, maxCPU)
	}
	return out
}

func firstNodeLabel(nodeLabels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(nodeLabels[k]); v != "" {
			return v
		}
	}
	return ""
}

func gpuModelSlug(model string) string {
	up := strings.ToUpper(strings.TrimSpace(model))
	switch {
	case strings.Contains(up, "B300"):
		return "b300"
	case strings.Contains(up, "B200"):
		return "b200"
	case strings.Contains(up, "H200"):
		return "h200"
	case strings.Contains(up, "H100"):
		return "h100"
	case strings.Contains(up, "H800"):
		return "h800"
	case strings.Contains(up, "H20"):
		return "h20"
	case strings.Contains(up, "A100"):
		return "a100"
	case strings.Contains(up, "A800"):
		return "a800"
	case strings.Contains(up, "L40S"):
		return "l40s"
	case strings.Contains(up, "L40"):
		return "l40"
	case strings.Contains(up, "L20"):
		return "l20"
	case strings.Contains(up, "L4"):
		return "l4"
	case strings.Contains(up, "A40"):
		return "a40"
	case strings.Contains(up, "V100"):
		return "v100"
	case strings.Contains(up, "A10"):
		return "a10"
	case strings.Contains(up, "T4"):
		return "t4"
	case strings.Contains(up, "5090"):
		return "5090"
	case strings.Contains(up, "5080"):
		return "5080"
	case strings.Contains(up, "4090"):
		return "4090"
	case strings.Contains(up, "3090"):
		return "3090"
	case strings.Contains(up, "910B"):
		return "910b"
	case strings.Contains(up, "MI300X"):
		return "mi300x"
	}
	if up == "" {
		return "generic"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(up) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "generic"
	}
	return res
}
