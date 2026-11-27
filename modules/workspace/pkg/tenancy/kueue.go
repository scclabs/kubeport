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
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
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
// kueueGroup is the API group every Kueue kind below belongs to.
const kueueGroup = "kueue.x-k8s.io"

// SupportedKueueVersions lists the Kueue API versions this build knows how to
// write, newest first. Kueue retires old versions (v1beta1 stopped being served
// in v0.20), so the version is resolved against the cluster at runtime instead
// of being hard-coded. Supporting a new version means adding it here and
// checking the field mapping in the builders below; the object shapes are not
// guaranteed to be identical across versions.
var SupportedKueueVersions = []string{"v1beta2", "v1beta1"}

// ErrKueueNotServed means the cluster serves none of SupportedKueueVersions for
// all three kinds the module projects.
var ErrKueueNotServed = errors.New("kueue api not served")

// Versions is the resolved set of Kueue GroupVersionKinds for one cluster.
type Versions struct {
	ResourceFlavor schema.GroupVersionKind
	ClusterQueue   schema.GroupVersionKind
	LocalQueue     schema.GroupVersionKind
	Cohort         schema.GroupVersionKind
	HasCohort      bool
}

// VersionsFor builds the kinds for one Kueue API version.
func VersionsFor(version string) Versions {
	return Versions{
		ResourceFlavor: schema.GroupVersionKind{Group: kueueGroup, Version: version, Kind: "ResourceFlavor"},
		ClusterQueue:   schema.GroupVersionKind{Group: kueueGroup, Version: version, Kind: "ClusterQueue"},
		LocalQueue:     schema.GroupVersionKind{Group: kueueGroup, Version: version, Kind: "LocalQueue"},
		Cohort:         schema.GroupVersionKind{Group: kueueGroup, Version: version, Kind: "Cohort"},
	}
}

// ResolveVersions returns the newest supported Kueue version that the cluster
// serves for all three core kinds, plus optional Cohort availability. It returns
// ErrKueueNotServed, wrapped with the versions it tried, when none matches.
func ResolveVersions(mapper meta.RESTMapper) (Versions, error) {
	if mapper == nil {
		return Versions{}, fmt.Errorf("%w: no RESTMapper", ErrKueueNotServed)
	}
	for _, v := range SupportedKueueVersions {
		vs := VersionsFor(v)
		if served(mapper, vs.ResourceFlavor) && served(mapper, vs.ClusterQueue) && served(mapper, vs.LocalQueue) {
			if served(mapper, vs.Cohort) {
				vs.HasCohort = true
			} else if v == "v1beta2" {
				v1alpha1Cohort := schema.GroupVersionKind{Group: kueueGroup, Version: "v1alpha1", Kind: "Cohort"}
				if served(mapper, v1alpha1Cohort) {
					vs.Cohort = v1alpha1Cohort
					vs.HasCohort = true
				}
			}
			return vs, nil
		}
	}
	return Versions{}, fmt.Errorf("%w: cluster serves none of %s for ResourceFlavor, ClusterQueue and LocalQueue",
		ErrKueueNotServed, strings.Join(SupportedKueueVersions, ", "))
}

// served reports whether the cluster's RESTMapper knows gvk.
func served(mapper meta.RESTMapper, gvk schema.GroupVersionKind) bool {
	_, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	return err == nil
}

// ResourceFlavor projects a ResourcePool (or the default flavor) onto a Kueue
// ResourceFlavor so ClusterQueue flavors always resolve to a backing object.
func ResourceFlavor(gvk schema.GroupVersionKind, flavor, poolName string, nodeLabels map[string]string) *unstructured.Unstructured {
	return ResourceFlavorWithTaints(gvk, flavor, poolName, nodeLabels, nil)
}

// ResourceFlavorWithTaints projects a ResourcePool onto a Kueue ResourceFlavor,
// including both spec.nodeLabels and spec.nodeTaints so Kueue admission matches
// physical pool taints (dedicated / tidal).
func ResourceFlavorWithTaints(gvk schema.GroupVersionKind, flavor, poolName string, nodeLabels map[string]string, taints []workspacev1alpha1.ResourcePoolTaint) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(gvk)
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
	if len(taints) > 0 {
		nt := make([]any, 0, len(taints))
		tols := make([]any, 0, len(taints))
		for _, t := range taints {
			eff := t.Effect
			if eff == "" {
				eff = "NoSchedule"
			}
			entry := map[string]any{
				"key":    t.Key,
				"effect": eff,
			}
			tol := map[string]any{
				"key":    t.Key,
				"effect": eff,
			}
			if t.Value != "" {
				entry["value"] = t.Value
				tol["operator"] = "Equal"
				tol["value"] = t.Value
			} else {
				tol["operator"] = "Exists"
			}
			nt = append(nt, entry)
			tols = append(tols, tol)
		}
		spec["nodeTaints"] = nt
		spec["tolerations"] = tols
	}
	obj.Object["spec"] = spec
	return obj
}

// FlavorQuota declares one ordered ResourceFlavor quota entry inside a projected
// ClusterQueue or Cohort.
type FlavorQuota struct {
	Name           string
	NominalGPU     int32
	BorrowLimit    int32
	BorrowLimitPtr *int32
	LendingLimit   *int32
}

// FlavorFungibilitySpec mirrors Kueue ClusterQueue.spec.flavorFungibility.
type FlavorFungibilitySpec struct {
	WhenCanBorrow  string
	WhenCanPreempt string
}

// ClusterQueueSpecOptions controls detailed ClusterQueue preemption, cohort,
// flavor fungibility, and admission-check projection.
type ClusterQueueSpecOptions struct {
	QueueName                  string
	Cohort                     string
	CohortLabel                string
	QueueClass                 string
	Flavors                    []FlavorQuota
	StopPolicy                 string
	WithinClusterQueue         string
	ReclaimWithinCohort        string
	BorrowWithinCohortPolicy   string
	BorrowMaxPriorityThreshold *int32
	FlavorFungibility          *FlavorFungibilitySpec
	AdmissionChecks            []string
}

// ClusterQueueName is the cluster-scoped queue name derived from a tenant queue.
func ClusterQueueName(namespace, name string) string {
	return namespace + "-" + name
}

// uncappedResources are the non-GPU resources every ClusterQueue and Cohort
// covers so workloads requesting them are not rejected as uncovered by Kueue.
var uncappedResources = []struct {
	name  string
	quota string
}{
	{kubeutil.ResourceRDMA, "1000000"},
	{"cpu", "1000000"},
	{"memory", "1Ei"},
	{"ephemeral-storage", "1Ei"},
}

func coveredResourcesList() []any {
	covered := make([]any, 0, 1+len(uncappedResources))
	covered = append(covered, kubeutil.ResourceNVIDIA)
	for _, u := range uncappedResources {
		covered = append(covered, u.name)
	}
	return covered
}

func buildFlavorObjects(flavors []FlavorQuota, includeLimits bool) []any {
	flavorObjs := make([]any, 0, len(flavors))
	for _, fq := range flavors {
		nom := fq.NominalGPU
		if nom < 0 {
			nom = 0
		}
		gpuQuota := map[string]any{
			"name":         kubeutil.ResourceNVIDIA,
			"nominalQuota": int64(nom),
		}
		if includeLimits {
			switch {
			case fq.BorrowLimitPtr != nil && *fq.BorrowLimitPtr >= 0:
				gpuQuota["borrowingLimit"] = int64(*fq.BorrowLimitPtr)
			case fq.BorrowLimit > 0:
				gpuQuota["borrowingLimit"] = int64(fq.BorrowLimit)
			}
			if fq.LendingLimit != nil && *fq.LendingLimit >= 0 {
				gpuQuota["lendingLimit"] = int64(*fq.LendingLimit)
			}
		}
		resources := make([]any, 0, 1+len(uncappedResources))
		resources = append(resources, gpuQuota)
		for _, u := range uncappedResources {
			resources = append(resources, map[string]any{"name": u.name, "nominalQuota": u.quota})
		}
		flavorObjs = append(flavorObjs, map[string]any{
			"name":      fq.Name,
			"resources": resources,
		})
	}
	return flavorObjs
}

// Cohort projects a ComputeCohort onto a Kueue Cohort (v1beta2/v1alpha1) carrying
// shared cluster elastic capacity and live tidal capacity in a single resourceGroup.
func Cohort(gvk schema.GroupVersionKind, name, parentCohort string, flavors []FlavorQuota) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(gvk)
	obj.SetName(name)
	obj.SetLabels(map[string]string{
		"app.kubernetes.io/managed-by": "kubeport",
	})
	spec := map[string]any{}
	if parentCohort != "" {
		spec["parentName"] = parentCohort
	}
	if len(flavors) > 0 {
		spec["resourceGroups"] = []any{map[string]any{
			"coveredResources": coveredResourcesList(),
			"flavors":          buildFlavorObjects(flavors, false),
		}}
	}
	obj.Object["spec"] = spec
	return obj
}

// ClusterQueue projects a Queue onto a Kueue ClusterQueue.
func ClusterQueue(gvk schema.GroupVersionKind, q *workspacev1alpha1.Queue, queueName, flavor string) *unstructured.Unstructured {
	return ClusterQueueWithCohort(gvk, q, queueName, flavor, "", "")
}

// ClusterQueueWithCohort projects a Queue onto a Kueue ClusterQueue optionally
// attached to a borrowing Cohort.
func ClusterQueueWithCohort(gvk schema.GroupVersionKind, q *workspacev1alpha1.Queue, queueName, flavor, cohort, cohortLabel string) *unstructured.Unstructured {
	nominal := q.Spec.NominalQuota
	if nominal <= 0 {
		nominal = 1
	}
	return ClusterQueueWithOptions(gvk, q, queueName, cohort, cohortLabel, []FlavorQuota{{
		Name:        flavor,
		NominalGPU:  nominal,
		BorrowLimit: q.Spec.BorrowLimit,
	}}, "")
}

// ClusterQueueWithOptions projects a Queue onto a Kueue ClusterQueue with
// ordered multi-flavor overflow support, dynamic nominal quotas (including 0),
// and Kueue stopPolicy ("None" | "Hold" | "HoldAndDrain").
func ClusterQueueWithOptions(
	gvk schema.GroupVersionKind,
	q *workspacev1alpha1.Queue,
	queueName, cohort, cohortLabel string,
	flavors []FlavorQuota,
	stopPolicy string,
) *unstructured.Unstructured {
	return ClusterQueueWithSpec(gvk, q, &ClusterQueueSpecOptions{
		QueueName:   queueName,
		Cohort:      cohort,
		CohortLabel: cohortLabel,
		Flavors:     flavors,
		StopPolicy:  stopPolicy,
	})
}

// ClusterQueueWithSpec projects a Queue onto a Kueue ClusterQueue using full
// v1beta2/v1beta1 cohort, preemption threshold, lendingLimit, and flavorFungibility controls.
func ClusterQueueWithSpec(
	gvk schema.GroupVersionKind,
	q *workspacev1alpha1.Queue,
	opts *ClusterQueueSpecOptions,
) *unstructured.Unstructured {
	if opts == nil {
		opts = &ClusterQueueSpecOptions{}
	}
	labels := map[string]string{
		wellknown.LabelWorkspace:       q.Spec.Workspace,
		"app.kubernetes.io/managed-by": "kubeport",
	}
	if q.Spec.ResourcePool != "" {
		labels[wellknown.LabelResourcePool] = q.Spec.ResourcePool
	}
	if opts.CohortLabel != "" {
		labels[wellknown.LabelCohort] = opts.CohortLabel
	}
	if opts.QueueClass != "" {
		labels[wellknown.LabelQueueClass] = opts.QueueClass
	}

	withinCQ := opts.WithinClusterQueue
	if withinCQ == "" {
		withinCQ = kueuePreemption(q.Spec.PreemptionPolicy)
	}
	reclaim := opts.ReclaimWithinCohort
	if reclaim == "" {
		reclaim = "Any"
	}
	borrowPolicy := opts.BorrowWithinCohortPolicy
	if borrowPolicy == "" {
		borrowPolicy = "LowerPriority"
	}
	borrowObj := map[string]any{
		"policy": borrowPolicy,
	}
	if opts.BorrowMaxPriorityThreshold != nil && borrowPolicy != "Never" {
		borrowObj["maxPriorityThreshold"] = int64(*opts.BorrowMaxPriorityThreshold)
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(gvk)
	obj.SetName(ClusterQueueName(q.Namespace, q.Name))
	obj.SetLabels(labels)
	if opts.QueueName != "" {
		obj.SetAnnotations(map[string]string{"kubeport.scclabs.dev/queue": opts.QueueName})
	}
	spec := map[string]any{
		"namespaceSelector": map[string]any{
			"matchLabels": map[string]any{wellknown.LabelWorkspace: q.Spec.Workspace},
		},
		"resourceGroups": []any{map[string]any{
			"coveredResources": coveredResourcesList(),
			"flavors":          buildFlavorObjects(opts.Flavors, true),
		}},
		"queueingStrategy": "BestEffortFIFO",
		"preemption": map[string]any{
			"withinClusterQueue":  withinCQ,
			"reclaimWithinCohort": reclaim,
			"borrowWithinCohort":  borrowObj,
		},
	}
	if opts.FlavorFungibility != nil {
		ff := map[string]any{}
		if opts.FlavorFungibility.WhenCanBorrow != "" {
			ff["whenCanBorrow"] = opts.FlavorFungibility.WhenCanBorrow
		}
		if opts.FlavorFungibility.WhenCanPreempt != "" {
			ff["whenCanPreempt"] = opts.FlavorFungibility.WhenCanPreempt
		}
		if len(ff) > 0 {
			spec["flavorFungibility"] = ff
		}
	}
	if len(opts.AdmissionChecks) > 0 {
		checks := make([]any, 0, len(opts.AdmissionChecks))
		for _, ac := range opts.AdmissionChecks {
			if ac != "" {
				checks = append(checks, ac)
			}
		}
		if len(checks) > 0 {
			spec["admissionChecks"] = checks
		}
	}
	if opts.Cohort != "" {
		// Kueue v1beta2 renamed ClusterQueue.spec.cohort -> spec.cohortName.
		if gvk.Version == "v1beta1" {
			spec["cohort"] = opts.Cohort
		} else {
			spec["cohortName"] = opts.Cohort
		}
	}
	if opts.StopPolicy != "" {
		spec["stopPolicy"] = opts.StopPolicy
	}
	obj.Object["spec"] = spec
	return obj
}

// LocalQueue is the namespace-scoped handle workloads point at.
func LocalQueue(gvk schema.GroupVersionKind, q *workspacev1alpha1.Queue, namespace string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(gvk)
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

// QueueStateWithStopPolicy projects ClusterQueue admission and tidal hold state onto Queue.status.state.
func QueueStateWithStopPolicy(suspended bool, stopPolicy string, admitted, pending int32) string {
	if stopPolicy == "Hold" || stopPolicy == "HoldAndDrain" {
		return "Suspended"
	}
	return QueueState(suspended, admitted, pending)
}

func parseUnstructuredGPUQty(raw any) int32 {
	switch v := raw.(type) {
	case int64:
		return int32(v)
	case float64:
		return int32(v)
	case string:
		if q, err := resource.ParseQuantity(v); err == nil {
			return int32(q.Value())
		}
	default:
		if q, err := resource.ParseQuantity(fmt.Sprint(v)); err == nil {
			return int32(q.Value())
		}
	}
	return 0
}

// ExtractClusterQueueFlavorUsage returns active GPU allocations or reservations keyed
// by Kueue ResourceFlavor name from a live ClusterQueue unstructured status map.
func ExtractClusterQueueFlavorUsage(cq *unstructured.Unstructured) map[string]int32 {
	if cq == nil {
		return nil
	}
	for _, field := range []string{"flavorsUsage", "flavorsReservation"} {
		flavors, found, _ := unstructured.NestedSlice(cq.Object, "status", field)
		if !found || len(flavors) == 0 {
			continue
		}
		byFlavor := map[string]int32{}
		var total int32
		for _, f := range flavors {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			flavorName, _ := fm["name"].(string)
			flavorName = strings.TrimSpace(flavorName)
			resources, _, _ := unstructured.NestedSlice(fm, "resources")
			var fSum int32
			for _, r := range resources {
				rm, ok := r.(map[string]any)
				if !ok || rm["name"] != kubeutil.ResourceNVIDIA {
					continue
				}
				fSum += parseUnstructuredGPUQty(rm["total"])
			}
			if fSum > 0 {
				total += fSum
				if flavorName != "" {
					byFlavor[flavorName] += fSum
				}
			}
		}
		if total > 0 {
			return byFlavor
		}
	}
	return nil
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
	for _, count := range ExtractClusterQueueFlavorUsage(cq) {
		admittedGPU += count
	}
	return runningJobs, pendingJobs, admittedGPU
}
