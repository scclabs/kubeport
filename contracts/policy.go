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

package contracts

import "slices"

// ResourcePolicy is the single source of truth for every Kubernetes resource
// exposed through kubeport's zero-translation REST aggregation, /v1/k8s/...
// passthrough, auto-generated OpenAPI 3.1 contract, and Helm RBAC checks.
//
// Deliberate omissions: secrets, pods, nodes, namespaces, serviceaccounts,
// RBAC, admission, and certificate APIs are never listed.
type ResourcePolicy struct {
	Group          string
	Version        string
	Resource       string
	Kind           string
	Namespaced     bool
	Writes         bool
	AdminWriteOnly bool
	Actions        []string
}

// APIVersion returns the Kubernetes apiVersion string ("v1" or "<group>/<version>").
func (p *ResourcePolicy) APIVersion() string {
	if p.Group == "" {
		return p.Version
	}
	return p.Group + "/" + p.Version
}

var workloadActions = []string{"diagnose", "logs", "exec"}

var resourcePolicies = []ResourcePolicy{
	// Core — namespace-scoped PVCs for volume lifecycle.
	{Group: "", Version: "v1", Resource: "persistentvolumeclaims", Kind: "PersistentVolumeClaim", Namespaced: true, Writes: true, Actions: []string{"diagnose"}},

	// datadock.scclabs.dev — cluster-scoped dataset catalog (admin-only) and tenant datasets.
	{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasetpools", Kind: "ClusterDatasetPool", Writes: true, AdminWriteOnly: true},
	{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasets", Kind: "ClusterDataset", Writes: true, AdminWriteOnly: true},
	{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "datasets", Kind: "Dataset", Namespaced: true, Writes: true},

	// devbox.scclabs.dev
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes", Kind: "DevBox", Namespaced: true, Writes: true, Actions: workloadActions},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxcommits", Kind: "DevBoxCommit", Namespaced: true, Writes: true},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxoperations", Kind: "DevBoxOperation", Namespaced: true, Writes: true},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxtemplates", Kind: "DevBoxTemplate", Writes: true, AdminWriteOnly: true},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "imageprewarms", Kind: "ImagePrewarm", Writes: true, AdminWriteOnly: true},

	// fileserver.scclabs.dev — the per-namespace WebDAV singleton is provisioned by
	// platform admins; tenants only wake it via volumes:file-session.
	{Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers", Kind: "FileServer", Namespaced: true, Writes: true, AdminWriteOnly: true},

	// imgbuild.scclabs.dev
	{Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds", Kind: "ImageBuild", Namespaced: true, Writes: true, Actions: workloadActions},

	// infer.scclabs.dev
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "inferenceservices", Kind: "InferenceService", Namespaced: true, Writes: true, Actions: workloadActions},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "lorabindings", Kind: "LoRABinding", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "modelroutes", Kind: "ModelRoute", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "rolloutchannels", Kind: "RolloutChannel", Namespaced: true, Writes: true},
	// Token rate-limit policies are platform governance: tenants must not lift their own limits.
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "tokenratelimitpolicies", Kind: "TokenRateLimitPolicy", Namespaced: true, Writes: true, AdminWriteOnly: true},

	// metering.scclabs.dev — billing/usage records are strictly read-only.
	{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourcemeters", Kind: "ResourceMeter"},
	{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages", Kind: "ResourceUsage", Namespaced: true},
	{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusagesummaries", Kind: "ResourceUsageSummary", Namespaced: true},

	// modelhub.scclabs.dev — cluster-scoped shared catalog & sync/warmup (admin-only), plus tenant private models.
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "clustermodelpools", Kind: "ClusterModelPool", Writes: true, AdminWriteOnly: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "clustermodels", Kind: "ClusterModel", Writes: true, AdminWriteOnly: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "models", Kind: "Model", Namespaced: true, Writes: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelsyncjobs", Kind: "ModelSyncJob", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelwarmups", Kind: "ModelWarmup", Writes: true, AdminWriteOnly: true},

	// obs.scclabs.dev — MetricsTenant/MetricsView are admin-writable; TenantAlertRule is tenant-writable.
	{Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "metricstenants", Kind: "MetricsTenant", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "metricsviews", Kind: "MetricsView", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "tenantalertrules", Kind: "TenantAlertRule", Namespaced: true, Writes: true},

	// sshgw.scclabs.dev — gateway infrastructure and access policies/grants are admin-writable; routes are namespace-writable.
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshaccesspolicies", Kind: "SSHAccessPolicy", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgatewayclasses", Kind: "SSHGatewayClass", Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways", Kind: "SSHGateway", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshreferencegrants", Kind: "SSHReferenceGrant", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshroutes", Kind: "SSHRoute", Namespaced: true, Writes: true},

	// trainjob.scclabs.dev
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "benchmarksuites", Kind: "BenchmarkSuite", Namespaced: true, Writes: true, Actions: workloadActions},
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintaskgroups", Kind: "TrainTaskGroup", Namespaced: true, Writes: true, Actions: workloadActions},
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintasks", Kind: "TrainTask", Namespaced: true, Writes: true, Actions: workloadActions},

	// voltrash.scclabs.dev — tenant-visible and restorable trashed volume records.
	{Group: "voltrash.scclabs.dev", Version: "v1alpha1", Resource: "trashedvolumes", Kind: "TrashedVolume", Namespaced: true, Writes: true},

	// workspace.scclabs.dev — cluster-scoped governance (cluster-admin only) and
	// namespace-scoped self-service addons (workspace-admin writable, member read-only).
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes", Kind: "InstanceType", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespaceaccesses", Kind: "NamespaceAccess", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespacenetworks", Kind: "NamespaceNetwork", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespaceobservabilities", Kind: "NamespaceObservability", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespacequotas", Kind: "NamespaceQuota", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespacequeues", Kind: "NamespaceQueue", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespaceregistries", Kind: "NamespaceRegistry", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "namespacestorages", Kind: "NamespaceStorage", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools", Kind: "ResourcePool", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces", Kind: "Workspace", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspacetemplates", Kind: "WorkspaceTemplate", Writes: true, AdminWriteOnly: true},
}

// Resources returns a defensive copy of the whitelisted resource policy table.
func Resources() []ResourcePolicy {
	out := make([]ResourcePolicy, len(resourcePolicies))
	for i := range resourcePolicies {
		out[i] = resourcePolicies[i]
		out[i].Actions = slices.Clone(resourcePolicies[i].Actions)
	}
	return out
}

type policyGVRKey struct {
	group    string
	version  string
	resource string
}

var (
	policyByGVR    = make(map[policyGVRKey]int, len(resourcePolicies))
	policyByPlural = make(map[string]int, len(resourcePolicies))
)

func init() {
	for i := range resourcePolicies {
		p := &resourcePolicies[i]
		k := policyGVRKey{group: p.Group, version: p.Version, resource: p.Resource}
		if _, exists := policyByGVR[k]; !exists {
			policyByGVR[k] = i
		}
		if _, exists := policyByPlural[p.Resource]; !exists {
			policyByPlural[p.Resource] = i
		}
	}
}

// LookupResource returns the ResourcePolicy for an exact group/version/resource triple in O(1).
func LookupResource(group, version, resource string) (ResourcePolicy, bool) {
	idx, ok := policyByGVR[policyGVRKey{group: group, version: version, resource: resource}]
	if !ok {
		return ResourcePolicy{}, false
	}
	p := &resourcePolicies[idx]
	cp := *p
	cp.Actions = slices.Clone(p.Actions)
	return cp, true
}

// LookupResourceByPlural resolves a globally unique plural resource name to its policy in O(1).
func LookupResourceByPlural(resource string) (ResourcePolicy, bool) {
	idx, ok := policyByPlural[resource]
	if !ok {
		return ResourcePolicy{}, false
	}
	p := &resourcePolicies[idx]
	cp := *p
	cp.Actions = slices.Clone(p.Actions)
	return cp, true
}
