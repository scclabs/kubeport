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

// Package capacity implements pure, cluster-free N+1 hot-spare accounting,
// capacity safety invariant evaluation, and managed ondemand/spot Queue derivation.
package capacity

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

// ManagedQueueAnnotation marks Queue objects owned and reconciled by WorkspaceReconciler.
const ManagedQueueAnnotation = "workspace.scclabs.dev/managed-queue"

// FlavorProjection holds the Kueue ResourceFlavor metadata and Cohort quota derived
// for one (gpuModel, rdma, provisioning) tuple.
type FlavorProjection struct {
	Name                string
	GPUModel            string
	RDMA                bool
	Provisioning        string
	NodeLabels          map[string]string
	Taints              []workspacev1alpha1.ResourcePoolTaint
	EffectiveCohortGPUs int32
	AdmissionCheck      string
	OwningPool          *workspacev1alpha1.ResourcePool
}

// CohortResult is the deterministic capacity computation output for one ComputeCohort.
type CohortResult struct {
	Phase         string
	InvariantHeld bool
	Reason        string
	Message       string
	Flavors       []workspacev1alpha1.CohortFlavorStatus
	Projections   []FlavorProjection
}

type familyKey struct {
	gpuModel string
	rdma     bool
}

type onDemandAcc struct {
	healthyNodes  int32
	schedGPUs     int32
	maxGPUPerNode int32
	reservedGPUs  int32
	hotSpareNodes int32
	hasHotSpare   bool
	owningPool    *workspacev1alpha1.ResourcePool
}

type tidalAcc struct {
	schedNodes int32
	schedGPUs  int32
	taints     []workspacev1alpha1.ResourcePoolTaint
	nodeLabels map[string]string
	owningPool *workspacev1alpha1.ResourcePool
}

type iaasSpotAcc struct {
	capGPUs        int32
	admissionCheck string
	taints         []workspacev1alpha1.ResourcePoolTaint
	nodeLabels     map[string]string
	owningPool     *workspacev1alpha1.ResourcePool
}

// EffectiveWorkspaceCohort returns the ComputeCohort name ws belongs to.
func EffectiveWorkspaceCohort(ws *workspacev1alpha1.Workspace, hasDefaultRootCohort bool) string {
	if ws == nil {
		if hasDefaultRootCohort {
			return wellknown.DefaultComputeCohort
		}
		return ""
	}
	if c := strings.TrimSpace(ws.Spec.Cohort); c != "" {
		return c
	}
	if hasDefaultRootCohort {
		return wellknown.DefaultComputeCohort
	}
	return ""
}

// EffectivePoolCohort returns the ComputeCohort name pool feeds capacity into.
func EffectivePoolCohort(pool *workspacev1alpha1.ResourcePool) string {
	if pool != nil && strings.TrimSpace(pool.Spec.Cohort) != "" {
		return strings.TrimSpace(pool.Spec.Cohort)
	}
	return wellknown.DefaultComputeCohort
}

// EffectivePoolProvisioning resolves a ResourcePool's mutually exclusive provisioning tier.
func EffectivePoolProvisioning(pool *workspacev1alpha1.ResourcePool) string {
	if pool == nil {
		return wellknown.ProvisioningOnDemand
	}
	if p := strings.TrimSpace(pool.Spec.Provisioning); p != "" {
		return p
	}
	if kubeutil.IsTidalPool(pool) {
		return wellknown.ProvisioningTidal
	}
	if pool.Spec.BillingMode == wellknown.BillingSpot {
		return wellknown.ProvisioningIaaSSpot
	}
	if pool.Spec.Mode == workspacev1alpha1.ResourcePoolModeSharedDevBox {
		return wellknown.ProvisioningSharedDevBox
	}
	return wellknown.ProvisioningOnDemand
}

// PoolFlavorName returns the canonical Kueue ResourceFlavor name (e.g. "h800-rdma-tidal")
// derived from p's hardware family and provisioning tier, or "" if unknown.
func PoolFlavorName(p *workspacev1alpha1.ResourcePool) string {
	fk, ok := poolFamilyKey(p, nil)
	if !ok {
		return ""
	}
	return wellknown.FlavorName(fk.gpuModel, fk.rdma, EffectivePoolProvisioning(p))
}

// ShouldManageWorkspaceQueues reports whether WorkspaceReconciler should
// automatically materialize the workspace's managed "ondemand" and "spot" Queues.
func ShouldManageWorkspaceQueues(ws *workspacev1alpha1.Workspace, cohorts []workspacev1alpha1.ComputeCohort) bool {
	if ws == nil {
		return false
	}
	if ws.Spec.ManagedQueues != nil {
		return *ws.Spec.ManagedQueues
	}
	if len(ws.Spec.ComputeQuotas) > 0 || ws.Spec.SpotQuota != nil {
		return true
	}
	return len(cohorts) > 0
}

// ComputeCohortCapacity evaluates N+1 hot spares, the capacity safety invariant,
// shared elastic headroom, and live tidal/IaaS spot capacities for cohort.
func ComputeCohortCapacity(
	cohort *workspacev1alpha1.ComputeCohort,
	nodes []corev1.Node,
	pools []workspacev1alpha1.ResourcePool,
	workspaces []workspacev1alpha1.Workspace,
) CohortResult {
	if cohort == nil {
		return CohortResult{Phase: "Ready", InvariantHeld: true}
	}
	hasDefaultRoot := cohort.Name == wellknown.DefaultComputeCohort

	onDemandByFam := map[familyKey]*onDemandAcc{}
	getOD := func(k familyKey) *onDemandAcc {
		if acc, ok := onDemandByFam[k]; ok {
			return acc
		}
		acc := &onDemandAcc{}
		onDemandByFam[k] = acc
		return acc
	}
	tidalByFam := map[familyKey]*tidalAcc{}
	iaasByFam := map[familyKey]*iaasSpotAcc{}

	// 1. Index ResourcePools belonging to this cohort.
	for i := range pools {
		p := &pools[i]
		if EffectivePoolCohort(p) != cohort.Name {
			continue
		}
		prov := EffectivePoolProvisioning(p)
		if prov == wellknown.ProvisioningSharedDevBox || len(p.Spec.ReservedForWorkspaces) > 0 {
			continue
		}
		k, ok := poolFamilyKey(p, nodes)
		if !ok {
			continue
		}
		switch prov {
		case wellknown.ProvisioningOnDemand:
			acc := getOD(k)
			if acc.owningPool == nil {
				acc.owningPool = p
			}
			if p.Spec.HotSpareNodes != nil {
				if !acc.hasHotSpare || *p.Spec.HotSpareNodes > acc.hotSpareNodes {
					acc.hotSpareNodes = *p.Spec.HotSpareNodes
					acc.hasHotSpare = true
				}
			}
		case wellknown.ProvisioningTidal:
			acc, exists := tidalByFam[k]
			if !exists {
				acc = &tidalAcc{
					nodeLabels: normalizedLabels(k.gpuModel, k.rdma, wellknown.ProvisioningTidal),
					owningPool: p,
				}
				tidalByFam[k] = acc
			}
			eff := kubeutil.EffectivePoolSpec(p)
			acc.taints = mergePoolTaints(acc.taints, ensureTidalTaints(eff.Taints))
			if kubeutil.IsPoolAcceptingNewWorkloads(p) {
				acc.schedNodes += p.Status.SchedulableNodes
				acc.schedGPUs += p.Status.SchedulableGPU
			}
		case wellknown.ProvisioningIaaSSpot:
			acc, exists := iaasByFam[k]
			if !exists {
				acc = &iaasSpotAcc{
					nodeLabels: normalizedLabels(k.gpuModel, k.rdma, wellknown.ProvisioningIaaSSpot),
					owningPool: p,
				}
				iaasByFam[k] = acc
			}
			acc.taints = mergePoolTaints(acc.taints, ensureIaaSSpotTaints(p.Spec.Taints))
			if p.Spec.IaaSCapGPUs > 0 {
				acc.capGPUs += p.Spec.IaaSCapGPUs
			} else {
				acc.capGPUs += p.Status.SchedulableGPU
			}
			if acc.admissionCheck == "" && p.Spec.AdmissionCheck != "" {
				acc.admissionCheck = p.Spec.AdmissionCheck
			}
		}
	}

	// 2. Scan live healthy on-demand Nodes belonging to this cohort.
	for i := range nodes {
		n := &nodes[i]
		if !isHealthySchedulableNode(n) {
			continue
		}
		matchedPool := matchingPoolForNode(n, pools)
		if matchedPool != nil {
			if EffectivePoolCohort(matchedPool) != cohort.Name {
				continue
			}
			if len(matchedPool.Spec.ReservedForWorkspaces) > 0 {
				continue
			}
		} else if cohort.Name != wellknown.DefaultComputeCohort {
			continue
		}

		gpuModel, rdma, prov := nodeIdentity(n, matchedPool)
		if prov != wellknown.ProvisioningOnDemand {
			continue
		}
		if matchedPool == nil && (n.Labels[wellknown.LabelNodePool] != "" || n.Labels[wellknown.TaintDedicatedPool] != "") {
			continue
		}
		k := familyKey{gpuModel: gpuModel, rdma: rdma}
		acc := getOD(k)
		acc.healthyNodes++
		gpus := nodealloc.NodeGPUCount(n)
		acc.schedGPUs += gpus
		if gpus > acc.maxGPUPerNode {
			acc.maxGPUPerNode = gpus
		}
	}

	// 3. Aggregate Workspace logical guaranteed GPUs in this cohort.
	for i := range workspaces {
		ws := &workspaces[i]
		if !ws.DeletionTimestamp.IsZero() {
			continue
		}
		if EffectiveWorkspaceCohort(ws, hasDefaultRoot) != cohort.Name {
			continue
		}
		for _, cq := range ws.Spec.ComputeQuotas {
			gpuModel := normalizeGPUModel(cq.GPUModel)
			k := familyKey{gpuModel: gpuModel, rdma: cq.RDMA}
			acc := getOD(k)
			acc.reservedGPUs += cq.GuaranteedGPUs
		}
	}

	// 4. Include Cohort-level IaaSSpotCapGPUs overrides if configured directly on ComputeCohort.
	for flavorName, capGPUs := range cohort.Spec.IaaSSpotCapGPUs {
		if k, prov, ok := parseFlavorKey(flavorName); ok && prov == wellknown.ProvisioningIaaSSpot {
			acc, exists := iaasByFam[k]
			if !exists {
				acc = &iaasSpotAcc{
					nodeLabels: normalizedLabels(k.gpuModel, k.rdma, wellknown.ProvisioningIaaSSpot),
					taints:     ensureIaaSSpotTaints(nil),
				}
				iaasByFam[k] = acc
			}
			if capGPUs > acc.capGPUs {
				acc.capGPUs = capGPUs
			}
		}
	}

	// 5. Compute per-flavor status and safety invariants.
	var (
		statuses      []workspacev1alpha1.CohortFlavorStatus
		projections   []FlavorProjection
		invariantOK   = true
		anyDegraded   = false
		oversubNames  []string
		degradedNames []string
	)

	odKeys := make([]familyKey, 0, len(onDemandByFam))
	for k := range onDemandByFam {
		odKeys = append(odKeys, k)
	}
	sortFamilyKeys(odKeys)

	for _, k := range odKeys {
		acc := onDemandByFam[k]
		flavorName := wellknown.FlavorName(k.gpuModel, k.rdma, wellknown.ProvisioningOnDemand)

		hotSpareNodes := resolveHotSpareNodes(cohort, flavorName, acc, k)
		hotSpareGPUs := hotSpareNodes * acc.maxGPUPerNode
		if acc.maxGPUPerNode == 0 && k.gpuModel != wellknown.GPUModelCPU && acc.reservedGPUs > 0 {
			hotSpareGPUs = 0
		}
		usable := acc.schedGPUs - hotSpareGPUs
		if usable < 0 {
			usable = 0
		}

		var effectiveCohort, sellableGuarantee, shortfall int32
		switch {
		case usable >= acc.reservedGPUs:
			effectiveCohort = usable - acc.reservedGPUs
			sellableGuarantee = effectiveCohort
		case acc.schedGPUs >= acc.reservedGPUs:
			// Hot-spare buffer absorbed node loss; throttle elastic headroom cleanly.
			effectiveCohort = acc.schedGPUs - acc.reservedGPUs
			sellableGuarantee = 0
			shortfall = acc.reservedGPUs - usable
			anyDegraded = true
			degradedNames = append(degradedNames, flavorName)
		default:
			// Severe outage breached guaranteed sum.
			effectiveCohort = 0
			sellableGuarantee = 0
			shortfall = acc.reservedGPUs - acc.schedGPUs
			invariantOK = false
			anyDegraded = true
			oversubNames = append(oversubNames, flavorName)
		}

		statuses = append(statuses, workspacev1alpha1.CohortFlavorStatus{
			Flavor:                flavorName,
			GPUModel:              k.gpuModel,
			RDMA:                  k.rdma,
			Provisioning:          wellknown.ProvisioningOnDemand,
			HealthyNodes:          acc.healthyNodes,
			SchedulableGPUs:       acc.schedGPUs,
			HotSpareGPUs:          hotSpareGPUs,
			ReservedWorkspaceGPUs: acc.reservedGPUs,
			EffectiveCohortGPUs:   effectiveCohort,
			SellableGuaranteeGPUs: sellableGuarantee,
			DegradedShortfallGPUs: shortfall,
		})
		projections = append(projections, FlavorProjection{
			Name:                flavorName,
			GPUModel:            k.gpuModel,
			RDMA:                k.rdma,
			Provisioning:        wellknown.ProvisioningOnDemand,
			NodeLabels:          normalizedLabels(k.gpuModel, k.rdma, wellknown.ProvisioningOnDemand),
			EffectiveCohortGPUs: effectiveCohort,
			OwningPool:          acc.owningPool,
		})
	}

	tidalKeys := make([]familyKey, 0, len(tidalByFam))
	for k := range tidalByFam {
		tidalKeys = append(tidalKeys, k)
	}
	sortFamilyKeys(tidalKeys)
	for _, k := range tidalKeys {
		acc := tidalByFam[k]
		flavorName := wellknown.FlavorName(k.gpuModel, k.rdma, wellknown.ProvisioningTidal)
		statuses = append(statuses, workspacev1alpha1.CohortFlavorStatus{
			Flavor:              flavorName,
			GPUModel:            k.gpuModel,
			RDMA:                k.rdma,
			Provisioning:        wellknown.ProvisioningTidal,
			HealthyNodes:        acc.schedNodes,
			SchedulableGPUs:     acc.schedGPUs,
			EffectiveCohortGPUs: acc.schedGPUs,
		})
		projections = append(projections, FlavorProjection{
			Name:                flavorName,
			GPUModel:            k.gpuModel,
			RDMA:                k.rdma,
			Provisioning:        wellknown.ProvisioningTidal,
			NodeLabels:          acc.nodeLabels,
			Taints:              acc.taints,
			EffectiveCohortGPUs: acc.schedGPUs,
			OwningPool:          acc.owningPool,
		})
	}

	iaasKeys := make([]familyKey, 0, len(iaasByFam))
	for k := range iaasByFam {
		iaasKeys = append(iaasKeys, k)
	}
	sortFamilyKeys(iaasKeys)
	for _, k := range iaasKeys {
		acc := iaasByFam[k]
		flavorName := wellknown.FlavorName(k.gpuModel, k.rdma, wellknown.ProvisioningIaaSSpot)
		statuses = append(statuses, workspacev1alpha1.CohortFlavorStatus{
			Flavor:              flavorName,
			GPUModel:            k.gpuModel,
			RDMA:                k.rdma,
			Provisioning:        wellknown.ProvisioningIaaSSpot,
			SchedulableGPUs:     acc.capGPUs,
			EffectiveCohortGPUs: acc.capGPUs,
		})
		projections = append(projections, FlavorProjection{
			Name:                flavorName,
			GPUModel:            k.gpuModel,
			RDMA:                k.rdma,
			Provisioning:        wellknown.ProvisioningIaaSSpot,
			NodeLabels:          acc.nodeLabels,
			Taints:              acc.taints,
			EffectiveCohortGPUs: acc.capGPUs,
			AdmissionCheck:      acc.admissionCheck,
			OwningPool:          acc.owningPool,
		})
	}

	phase := "Ready"
	reason := "InvariantHeld"
	msg := fmt.Sprintf("reconciled %d flavor(s) within N+1 hot-spare safety bounds", len(statuses))
	if !invariantOK {
		phase = "Oversubscribed"
		reason = "InsufficientHealthyCapacity"
		msg = fmt.Sprintf("guaranteed workspace quotas exceed healthy physical GPUs on: %s", strings.Join(oversubNames, ", "))
	} else if anyDegraded {
		phase = "Degraded"
		reason = "HotSpareConsumed"
		msg = fmt.Sprintf("hot-spare reserve absorbed node loss; elastic headroom throttled on: %s", strings.Join(degradedNames, ", "))
	}

	return CohortResult{
		Phase:         phase,
		InvariantHeld: invariantOK,
		Reason:        reason,
		Message:       msg,
		Flavors:       statuses,
		Projections:   projections,
	}
}

// BuildManagedQueues constructs the desired managed "ondemand" and (unless
// disabled) "spot" Queue objects for ws inside its tenant namespace.
func BuildManagedQueues(
	ws *workspacev1alpha1.Workspace,
	cohorts []workspacev1alpha1.ComputeCohort,
	pools []workspacev1alpha1.ResourcePool,
) []*workspacev1alpha1.Queue {
	if ws == nil || ws.Name == "" {
		return nil
	}
	ns := wellknown.WorkspaceNamespace(ws.Name)
	hasDefault := false
	for i := range cohorts {
		if cohorts[i].Name == wellknown.DefaultComputeCohort {
			hasDefault = true
			break
		}
	}
	cohortName := EffectiveWorkspaceCohort(ws, hasDefault)
	if cohortName == "" {
		cohortName = wellknown.DefaultComputeCohort
	}

	var targetCohort *workspacev1alpha1.ComputeCohort
	for i := range cohorts {
		if cohorts[i].Name == cohortName {
			targetCohort = &cohorts[i]
			break
		}
	}

	families := map[familyKey]bool{}
	tidalAvailable := map[familyKey]bool{}
	iaasAvailable := map[familyKey]bool{}
	iaasChecks := map[familyKey]string{}

	if targetCohort != nil {
		for _, fl := range targetCohort.Status.Flavors {
			fk := familyKey{gpuModel: normalizeGPUModel(fl.GPUModel), rdma: fl.RDMA}
			families[fk] = true
			switch fl.Provisioning {
			case wellknown.ProvisioningTidal:
				tidalAvailable[fk] = true
			case wellknown.ProvisioningIaaSSpot:
				iaasAvailable[fk] = true
			}
		}
		for flName := range targetCohort.Spec.IaaSSpotCapGPUs {
			if fk, prov, ok := parseFlavorKey(flName); ok && prov == wellknown.ProvisioningIaaSSpot {
				families[fk] = true
				iaasAvailable[fk] = true
			}
		}
	}

	hasCohortFlavors := targetCohort != nil && len(targetCohort.Status.Flavors) > 0
	for i := range pools {
		p := &pools[i]
		if EffectivePoolCohort(p) != cohortName {
			continue
		}
		prov := EffectivePoolProvisioning(p)
		if prov == wellknown.ProvisioningSharedDevBox || len(p.Spec.ReservedForWorkspaces) > 0 {
			continue
		}
		fk, ok := poolFamilyKey(p, nil)
		if !ok {
			continue
		}
		if prov == wellknown.ProvisioningIaaSSpot && p.Spec.AdmissionCheck != "" {
			if families[fk] || !hasCohortFlavors {
				if iaasChecks[fk] == "" {
					iaasChecks[fk] = p.Spec.AdmissionCheck
				}
			} else {
				for existingFK := range families {
					if existingFK.gpuModel == fk.gpuModel && iaasChecks[existingFK] == "" {
						iaasChecks[existingFK] = p.Spec.AdmissionCheck
					}
				}
			}
		}
		if hasCohortFlavors && (prov == wellknown.ProvisioningOnDemand || p.Spec.GPUModel == "") {
			continue
		}
		families[fk] = true
		switch prov {
		case wellknown.ProvisioningTidal:
			tidalAvailable[fk] = true
		case wellknown.ProvisioningIaaSSpot:
			iaasAvailable[fk] = true
		}
	}

	wsQuotaByFam := map[familyKey]workspacev1alpha1.WorkspaceComputeQuota{}
	for _, cq := range ws.Spec.ComputeQuotas {
		fk := familyKey{gpuModel: normalizeGPUModel(cq.GPUModel), rdma: cq.RDMA}
		families[fk] = true
		wsQuotaByFam[fk] = cq
	}
	if ws.Spec.SpotQuota != nil {
		for famStr := range ws.Spec.SpotQuota.BorrowLimitByFlavor {
			if fk, ok := parseFamilyKey(famStr); ok {
				families[fk] = true
			}
		}
	}

	famKeys := make([]familyKey, 0, len(families))
	for fk := range families {
		famKeys = append(famKeys, fk)
	}
	sortFamilyKeys(famKeys)

	onDemandFlavors := make([]workspacev1alpha1.QueueFlavorQuota, 0, len(famKeys))
	for _, fk := range famKeys {
		flName := wellknown.FlavorName(fk.gpuModel, fk.rdma, wellknown.ProvisioningOnDemand)
		entry := workspacev1alpha1.QueueFlavorQuota{Name: flName}
		if cq, ok := wsQuotaByFam[fk]; ok {
			entry.NominalQuota = cq.GuaranteedGPUs
			entry.BorrowLimit = cq.BorrowLimitGPUs
			entry.LendingLimit = cq.LendingLimitGPUs
		}
		onDemandFlavors = append(onDemandFlavors, entry)
	}
	if len(onDemandFlavors) == 0 {
		onDemandFlavors = append(onDemandFlavors, workspacev1alpha1.QueueFlavorQuota{
			Name:         wellknown.FlavorName(wellknown.GPUModelCPU, false, wellknown.ProvisioningOnDemand),
			NominalQuota: 0,
		})
	}

	thresh := wellknown.DefaultBorrowMaxPriorityThreshold
	qLabels := map[string]string{
		wellknown.LabelWorkspace:       ws.Name,
		"app.kubernetes.io/managed-by": "kubeport",
	}
	ann := map[string]string{
		ManagedQueueAnnotation: "true",
	}

	out := []*workspacev1alpha1.Queue{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:        wellknown.QueueOnDemand,
				Namespace:   ns,
				Labels:      kubeutil.CopyMap(qLabels),
				Annotations: kubeutil.CopyMap(ann),
			},
			Spec: workspacev1alpha1.QueueSpec{
				Workspace:                  ws.Name,
				DisplayName:                "On-Demand (Guaranteed + Elastic)",
				QueueClass:                 "OnDemand",
				Cohort:                     cohortName,
				PreemptionPolicy:           "LowerPriority",
				BorrowMaxPriorityThreshold: &thresh,
				Flavors:                    onDemandFlavors,
			},
		},
	}

	spotEnabled := ws.Spec.SpotQuota == nil || ws.Spec.SpotQuota.Enabled == nil || *ws.Spec.SpotQuota.Enabled
	if !spotEnabled {
		return out
	}

	allowTidal := ws.Spec.SpotQuota == nil || ws.Spec.SpotQuota.AllowTidal == nil || *ws.Spec.SpotQuota.AllowTidal
	allowIaaS := ws.Spec.SpotQuota != nil && ws.Spec.SpotQuota.AllowIaaSSpot != nil && *ws.Spec.SpotQuota.AllowIaaSSpot

	spotFlavors := make([]workspacev1alpha1.QueueFlavorQuota, 0, len(famKeys)*3)
	var spotChecks []string
	seenCheck := map[string]bool{}
	for _, fk := range famKeys {
		famStr := wellknown.HardwareFamilyKey(fk.gpuModel, fk.rdma)
		var borrowLimit *int32
		if ws.Spec.SpotQuota != nil {
			if lim, ok := ws.Spec.SpotQuota.BorrowLimitByFlavor[famStr]; ok {
				v := lim
				borrowLimit = &v
			} else if lim, ok := ws.Spec.SpotQuota.BorrowLimitByFlavor[fk.gpuModel]; ok {
				v := lim
				borrowLimit = &v
			}
		}
		spotFlavors = append(spotFlavors, workspacev1alpha1.QueueFlavorQuota{
			Name:         wellknown.FlavorName(fk.gpuModel, fk.rdma, wellknown.ProvisioningOnDemand),
			NominalQuota: 0,
			BorrowLimit:  borrowLimit,
		})
		if allowTidal && tidalAvailable[fk] {
			spotFlavors = append(spotFlavors, workspacev1alpha1.QueueFlavorQuota{
				Name:         wellknown.FlavorName(fk.gpuModel, fk.rdma, wellknown.ProvisioningTidal),
				NominalQuota: 0,
				BorrowLimit:  borrowLimit,
			})
		}
		if allowIaaS && iaasAvailable[fk] {
			spotFlavors = append(spotFlavors, workspacev1alpha1.QueueFlavorQuota{
				Name:         wellknown.FlavorName(fk.gpuModel, fk.rdma, wellknown.ProvisioningIaaSSpot),
				NominalQuota: 0,
				BorrowLimit:  borrowLimit,
			})
			if ac := iaasChecks[fk]; ac != "" && !seenCheck[ac] {
				seenCheck[ac] = true
				spotChecks = append(spotChecks, ac)
			}
		}
	}
	if len(spotFlavors) == 0 {
		spotFlavors = append(spotFlavors, workspacev1alpha1.QueueFlavorQuota{
			Name:         wellknown.FlavorName(wellknown.GPUModelCPU, false, wellknown.ProvisioningOnDemand),
			NominalQuota: 0,
		})
	}
	sort.Strings(spotChecks)

	out = append(out, &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{
			Name:        wellknown.QueueSpot,
			Namespace:   ns,
			Labels:      kubeutil.CopyMap(qLabels),
			Annotations: kubeutil.CopyMap(ann),
		},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:        ws.Name,
			DisplayName:      "Spot & Tidal (Preemptible Waterfall)",
			QueueClass:       "Spot",
			Cohort:           cohortName,
			PreemptionPolicy: "Never",
			FlavorFungibility: &workspacev1alpha1.QueueFlavorFungibility{
				WhenCanBorrow:  "MayStopSearch",
				WhenCanPreempt: "TryNextFlavor",
			},
			Flavors:         spotFlavors,
			AdmissionChecks: spotChecks,
		},
	})
	return out
}

func resolveHotSpareNodes(cohort *workspacev1alpha1.ComputeCohort, flavorName string, acc *onDemandAcc, k familyKey) int32 {
	if k.gpuModel == wellknown.GPUModelCPU {
		return 0
	}
	if acc.hasHotSpare {
		return acc.hotSpareNodes
	}
	if cohort.Spec.HotSpareDefaults != nil {
		if n, ok := cohort.Spec.HotSpareDefaults.PerFlavorNodes[flavorName]; ok {
			return n
		}
		return cohort.Spec.HotSpareDefaults.DefaultNodes
	}
	return 0
}

func isHealthySchedulableNode(node *corev1.Node) bool {
	if node == nil || !node.DeletionTimestamp.IsZero() {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/control-plane"]; ok {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/master"]; ok {
		return false
	}
	if !nodealloc.NodeReady(node) || node.Spec.Unschedulable {
		return false
	}
	if nodealloc.NodeHasTaintKey(node, wellknown.TaintNodeWarming) || nodealloc.NodeHasTaintKey(node, wellknown.TaintTidalDraining) {
		return false
	}
	return true
}

func matchingPoolForNode(node *corev1.Node, pools []workspacev1alpha1.ResourcePool) *workspacev1alpha1.ResourcePool {
	var fallback *workspacev1alpha1.ResourcePool
	for i := range pools {
		p := &pools[i]
		matched := (len(p.Spec.NodeSelector) > 0 && labels.SelectorFromSet(p.Spec.NodeSelector).Matches(labels.Set(node.Labels))) ||
			node.Labels[wellknown.LabelNodePool] == p.Name ||
			node.Labels[wellknown.LabelAutoPool] == p.Name
		if !matched {
			continue
		}
		if EffectivePoolProvisioning(p) == wellknown.ProvisioningSharedDevBox {
			if fallback == nil {
				fallback = p
			}
			continue
		}
		return p
	}
	return fallback
}

func nodeIdentity(node *corev1.Node, pool *workspacev1alpha1.ResourcePool) (gpuModel string, rdma bool, prov string) {
	gpuModel = strings.TrimSpace(node.Labels[wellknown.LabelGPUModel])
	if gpuModel == "" {
		if nodealloc.NodeGPUCount(node) > 0 || nodealloc.NodeGPUModel(node) != "" {
			gpuModel = nodealloc.GPUSlug(nodealloc.NodeGPUModel(node))
		} else {
			gpuModel = wellknown.GPUModelCPU
		}
	} else {
		gpuModel = normalizeGPUModel(gpuModel)
	}
	switch node.Labels[wellknown.LabelNetworkRDMA] {
	case "true":
		rdma = true
	case "false":
		rdma = false
	default:
		rdma = nodealloc.NodeHasRDMA(node)
	}
	prov = strings.TrimSpace(node.Labels[wellknown.LabelCapacityProvisioning])
	if prov == "" {
		switch {
		case pool != nil:
			prov = EffectivePoolProvisioning(pool)
		case node.Labels[wellknown.LabelNodeLifecycle] == wellknown.NodeLifecycleTidal || nodealloc.NodeHasTaintKey(node, wellknown.TaintTidalPool):
			prov = wellknown.ProvisioningTidal
		case nodealloc.NodeHasTaintKey(node, wellknown.TaintIaaSSpotPool):
			prov = wellknown.ProvisioningIaaSSpot
		default:
			prov = wellknown.ProvisioningOnDemand
		}
	}
	return gpuModel, rdma, prov
}

func poolFamilyKey(p *workspacev1alpha1.ResourcePool, nodes []corev1.Node) (familyKey, bool) {
	if p == nil {
		return familyKey{}, false
	}
	if m := strings.TrimSpace(p.Spec.GPUModel); m != "" {
		return familyKey{gpuModel: normalizeGPUModel(m), rdma: p.Spec.RDMAEnabled}, true
	}
	if m := strings.TrimSpace(p.Spec.NodeSelector[wellknown.LabelGPUModel]); m != "" {
		rdma := p.Spec.RDMAEnabled || p.Spec.NodeSelector[wellknown.LabelNetworkRDMA] == "true"
		return familyKey{gpuModel: normalizeGPUModel(m), rdma: rdma}, true
	}
	if len(p.Spec.NodeSelector) > 0 && len(nodes) > 0 {
		sel := labels.SelectorFromSet(p.Spec.NodeSelector)
		for i := range nodes {
			if sel.Matches(labels.Set(nodes[i].Labels)) {
				m, r, _ := nodeIdentity(&nodes[i], p)
				return familyKey{gpuModel: m, rdma: r}, true
			}
		}
	}
	if m := nodealloc.FirstNodeLabel(p.Spec.NodeSelector, "nvidia.com/gpu.product", "gpu.nvidia.com/model", "accelerator", "kubeport.scclabs.dev/gpu-type"); m != "" {
		rdma := p.Spec.RDMAEnabled || p.Spec.NodeSelector[wellknown.LabelNetworkRDMA] == "true"
		return familyKey{gpuModel: normalizeGPUModel(m), rdma: rdma}, true
	}
	if fk, _, ok := parseFlavorKey(p.Name); ok {
		if p.Spec.RDMAEnabled {
			fk.rdma = true
		}
		return fk, true
	}
	if fk, ok := parseFamilyKey(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(p.Name, "elastic-"), "tidal-"), "spot-")); ok {
		if p.Spec.RDMAEnabled {
			fk.rdma = true
		}
		return fk, true
	}
	return familyKey{}, false
}

func normalizeGPUModel(model string) string {
	s := strings.TrimSpace(model)
	if s == "" || strings.EqualFold(s, wellknown.GPUModelCPU) {
		return wellknown.GPUModelCPU
	}
	return nodealloc.GPUSlug(s)
}

func parseFamilyKey(s string) (familyKey, bool) {
	s = wellknown.SanitizeName(s)
	if s == "" {
		return familyKey{}, false
	}
	if s == wellknown.GPUModelCPU {
		return familyKey{gpuModel: wellknown.GPUModelCPU, rdma: false}, true
	}
	if strings.HasSuffix(s, "-rdma") {
		base := strings.TrimSuffix(s, "-rdma")
		if base != "" {
			return familyKey{gpuModel: normalizeGPUModel(base), rdma: true}, true
		}
	}
	return familyKey{gpuModel: normalizeGPUModel(s), rdma: false}, true
}

// FlavorFamilyKey converts a Kueue ResourceFlavor name (e.g. "h800-rdma-ondemand")
// into its normalized hardware family key (e.g. "h800-rdma").
func FlavorFamilyKey(flavorName string) (string, bool) {
	if fk, _, ok := parseFlavorKey(flavorName); ok {
		return wellknown.HardwareFamilyKey(fk.gpuModel, fk.rdma), true
	}
	return "", false
}

func parseFlavorKey(flavorName string) (familyKey, string, bool) {
	for _, prov := range []string{
		wellknown.ProvisioningOnDemand,
		wellknown.ProvisioningTidal,
		wellknown.ProvisioningIaaSSpot,
		wellknown.ProvisioningSharedDevBox,
	} {
		suffix := "-" + prov
		if strings.HasSuffix(flavorName, suffix) {
			famPart := strings.TrimSuffix(flavorName, suffix)
			if fk, ok := parseFamilyKey(famPart); ok {
				return fk, prov, true
			}
		}
	}
	return familyKey{}, "", false
}

func normalizedLabels(gpuModel string, rdma bool, prov string) map[string]string {
	rdmaStr := "false"
	if rdma {
		rdmaStr = "true"
	}
	return map[string]string{
		wellknown.LabelGPUModel:             gpuModel,
		wellknown.LabelNetworkRDMA:          rdmaStr,
		wellknown.LabelCapacityProvisioning: prov,
	}
}

func ensureTidalTaints(existing []workspacev1alpha1.ResourcePoolTaint) []workspacev1alpha1.ResourcePoolTaint {
	for _, t := range existing {
		if t.Key == wellknown.TaintTidalPool {
			return existing
		}
	}
	return append(append([]workspacev1alpha1.ResourcePoolTaint(nil), existing...), workspacev1alpha1.ResourcePoolTaint{
		Key:    wellknown.TaintTidalPool,
		Effect: string(corev1.TaintEffectNoSchedule),
	})
}

func ensureIaaSSpotTaints(existing []workspacev1alpha1.ResourcePoolTaint) []workspacev1alpha1.ResourcePoolTaint {
	for _, t := range existing {
		if t.Key == wellknown.TaintIaaSSpotPool {
			return existing
		}
	}
	return append(append([]workspacev1alpha1.ResourcePoolTaint(nil), existing...), workspacev1alpha1.ResourcePoolTaint{
		Key:    wellknown.TaintIaaSSpotPool,
		Value:  "true",
		Effect: string(corev1.TaintEffectNoSchedule),
	})
}

func mergePoolTaints(dst, src []workspacev1alpha1.ResourcePoolTaint) []workspacev1alpha1.ResourcePoolTaint {
	out := append([]workspacev1alpha1.ResourcePoolTaint(nil), dst...)
	for _, s := range src {
		dup := false
		for _, d := range out {
			if d.Key == s.Key && d.Value == s.Value && d.Effect == s.Effect {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, s)
		}
	}
	return out
}

func sortFamilyKeys(keys []familyKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].gpuModel != keys[j].gpuModel {
			return keys[i].gpuModel < keys[j].gpuModel
		}
		return !keys[i].rdma && keys[j].rdma
	})
}
