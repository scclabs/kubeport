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

package tenancy

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Kueue group/version and the kinds the module projects into.
//
// The objects are built as unstructured values on purpose: Kueue is an
// optional dependency installed by the platform chart, and a controller that
// hard-imported its Go types would refuse to start on a cluster without it.
var (
	// ResourceFlavorGVK is kueue.x-k8s.io/v1beta1 ResourceFlavor.
	ResourceFlavorGVK = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "ResourceFlavor"}
	// ClusterQueueGVK is kueue.x-k8s.io/v1beta1 ClusterQueue.
	ClusterQueueGVK = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "ClusterQueue"}
	// LocalQueueGVK is kueue.x-k8s.io/v1beta1 LocalQueue.
	LocalQueueGVK = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta1", Kind: "LocalQueue"}
)

// ResourceFlavor projects a ResourcePool (or the default flavor) onto a Kueue
// ResourceFlavor so ClusterQueue flavors always resolve to a backing object.
func ResourceFlavor(flavor, poolName string, nodeLabels map[string]string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(ResourceFlavorGVK)
	obj.SetName(flavor)
	labels := map[string]string{
		"app.kubernetes.io/managed-by": "kubeport",
	}
	if poolName != "" {
		labels[wellknown.LabelResourcePool] = poolName
	}
	obj.SetLabels(labels)
	spec := map[string]any{}
	if len(nodeLabels) > 0 {
		nl := make(map[string]any, len(nodeLabels))
		for k, v := range nodeLabels {
			nl[k] = v
		}
		spec["nodeLabels"] = nl
	}
	obj.Object["spec"] = spec
	return obj
}

// ClusterQueueName is the cluster-scoped queue name derived from a tenant queue.
func ClusterQueueName(namespace, name string) string {
	return namespace + "-" + name
}

// ClusterQueue projects a Queue onto a Kueue ClusterQueue.
//
// The nominal quota is expressed in GPUs because every kubeport pool is
// GPU-shaped; CPU and memory follow from the flavor table, and Kueue only
// needs the scarce resource to make fair-sharing decisions correct.
func ClusterQueue(q *workspacev1alpha1.Queue, queueName, flavor string) *unstructured.Unstructured {
	return ClusterQueueWithCohort(q, queueName, flavor, "", "")
}

// ClusterQueueWithCohort projects a Queue onto a Kueue ClusterQueue optionally
// attached to a borrowing Cohort so peer Workspaces sharing a cohort can borrow
// idle GPUs without leaking across unrelated Workspaces.
func ClusterQueueWithCohort(q *workspacev1alpha1.Queue, queueName, flavor, cohort, cohortLabel string) *unstructured.Unstructured {
	nominal := q.Spec.NominalQuota
	if nominal <= 0 {
		nominal = 1
	}
	quota := map[string]any{
		"name":         kubeutil.ResourceNVIDIA,
		"nominalQuota": int64(nominal),
	}
	if q.Spec.BorrowLimit > 0 {
		quota["borrowingLimit"] = int64(q.Spec.BorrowLimit)
	}

	labels := map[string]string{
		wellknown.LabelWorkspace:       q.Spec.Workspace,
		wellknown.LabelResourcePool:    q.Spec.ResourcePool,
		"app.kubernetes.io/managed-by": "kubeport",
	}
	if cohortLabel != "" {
		labels[wellknown.LabelCohort] = cohortLabel
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(ClusterQueueGVK)
	obj.SetName(ClusterQueueName(q.Namespace, q.Name))
	obj.SetLabels(labels)
	if queueName != "" {
		obj.SetAnnotations(map[string]string{"kubeport.scclabs.dev/queue": queueName})
	}
	spec := map[string]any{
		"namespaceSelector": map[string]any{
			"matchLabels": map[string]any{wellknown.LabelWorkspace: q.Spec.Workspace},
		},
		"resourceGroups": []any{map[string]any{
			"coveredResources": []any{kubeutil.ResourceNVIDIA},
			"flavors":          []any{map[string]any{"name": flavor, "resources": []any{quota}}},
		}},
		"queueingStrategy": "BestEffortFIFO",
		"preemption": map[string]any{
			"withinClusterQueue":  kueuePreemption(q.Spec.PreemptionPolicy),
			"reclaimWithinCohort": "Any",
			"borrowWithinCohort": map[string]any{
				"policy": "LowerPriority",
			},
		},
	}
	if cohort != "" {
		spec["cohort"] = cohort
	}
	obj.Object["spec"] = spec
	return obj
}

// LocalQueue is the namespace-scoped handle workloads point at.
func LocalQueue(q *workspacev1alpha1.Queue, namespace string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(LocalQueueGVK)
	obj.SetNamespace(namespace)
	obj.SetName(q.Name)
	obj.SetLabels(map[string]string{
		wellknown.LabelWorkspace:       q.Spec.Workspace,
		"app.kubernetes.io/managed-by": "kubeport",
	})
	obj.Object["spec"] = map[string]any{"clusterQueue": ClusterQueueName(q.Namespace, q.Name)}
	return obj
}

// kueuePreemption maps the platform policy onto Kueue's vocabulary.
func kueuePreemption(policy string) string {
	switch policy {
	case "Never":
		return "Never"
	case "LowerOrEqualPriority":
		return "LowerOrEqualPriority"
	default:
		return "LowerPriority"
	}
}

// QueueState projects ClusterQueue admission status onto the platform phase.
func QueueState(suspended bool, admitted, pending int32) string {
	switch {
	case suspended:
		return "Suspended"
	case pending > 0:
		return "Closed"
	default:
		_ = admitted
		return "Open"
	}
}

// ExtractClusterQueueStatus reads admitted/pending workloads and allocated GPUs
// from a live Kueue ClusterQueue unstructured status map.
func ExtractClusterQueueStatus(cq *unstructured.Unstructured) (runningJobs, pendingJobs, admittedGPU int32) {
	if cq == nil {
		return 0, 0, 0
	}
	if admitted, ok, _ := unstructured.NestedInt64(cq.Object, "status", "admittedWorkloads"); ok && admitted > 0 {
		runningJobs = int32(admitted)
	}
	if pending, ok, _ := unstructured.NestedInt64(cq.Object, "status", "pendingWorkloads"); ok && pending > 0 {
		pendingJobs = int32(pending)
	}
	for _, field := range []string{"flavorsUsage", "flavorsReservation"} {
		flavors, found, _ := unstructured.NestedSlice(cq.Object, "status", field)
		if !found || len(flavors) == 0 {
			continue
		}
		var sum int32
		for _, f := range flavors {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			resources, _, _ := unstructured.NestedSlice(fm, "resources")
			for _, r := range resources {
				rm, ok := r.(map[string]any)
				if !ok || rm["name"] != kubeutil.ResourceNVIDIA {
					continue
				}
				switch v := rm["total"].(type) {
				case int64:
					sum += int32(v)
				case float64:
					sum += int32(v)
				case string:
					if q, err := resource.ParseQuantity(v); err == nil {
						sum += int32(q.Value())
					}
				default:
					if q, err := resource.ParseQuantity(fmt.Sprint(v)); err == nil {
						sum += int32(q.Value())
					}
				}
			}
		}
		if sum > 0 {
			admittedGPU = sum
			break
		}
	}
	return runningJobs, pendingJobs, admittedGPU
}
