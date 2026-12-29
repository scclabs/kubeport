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
// passthrough, auto-generated OpenAPI 3.1 contract, capability probes,
// overview counters, troubleshooting action routes, and Helm RBAC checks.
//
// Deliberate omissions: secrets, pods, nodes, namespaces, serviceaccounts,
// RBAC, admission, and certificate APIs are never listed.
type ResourcePolicy struct {
	Subchart        string
	Feature         string
	OverviewKey     string
	Group           string
	Version         string
	Resource        string
	Kind            string
	Namespaced      bool
	Writes          bool
	AdminWriteOnly  bool
	CountInOverview bool
	Actions         []string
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

	// auth.scclabs.dev — Gateway API HTTP/gRPC IP CIDR access policies (workspace/cluster-admin writable).
	{Subchart: "gateway-authz", Feature: "gatewayAuthz", Group: "auth.scclabs.dev", Version: "v1alpha1", Resource: "httpaccesspolicies", Kind: "HTTPAccessPolicy", Namespaced: true, Writes: true, AdminWriteOnly: true},

	// datadock.scclabs.dev — cluster-scoped dataset catalog (admin-only) and tenant datasets.
	{Subchart: "datadock", Feature: "datasets", Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasetpools", Kind: "ClusterDatasetPool", Writes: true, AdminWriteOnly: true},
	{Subchart: "datadock", Feature: "datasets", Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasets", Kind: "ClusterDataset", Writes: true, AdminWriteOnly: true},
	{Subchart: "datadock", Feature: "datasets", OverviewKey: "datasets", CountInOverview: true, Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "datasets", Kind: "Dataset", Namespaced: true, Writes: true},

	// devbox.scclabs.dev
	{Subchart: "devbox", Feature: "devboxes", OverviewKey: "devboxes", CountInOverview: true, Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes", Kind: "DevBox", Namespaced: true, Writes: true, Actions: workloadActions},
	{Subchart: "devbox", Feature: "devboxes", Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxcommits", Kind: "DevBoxCommit", Namespaced: true, Writes: true},
	{Subchart: "devbox", Feature: "devboxes", Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxoperations", Kind: "DevBoxOperation", Namespaced: true, Writes: true},
	{Subchart: "devbox", Feature: "devboxes", Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxtemplates", Kind: "DevBoxTemplate", Writes: true, AdminWriteOnly: true},
	{Subchart: "devbox", Feature: "devboxes", Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "imageprewarms", Kind: "ImagePrewarm", Writes: true, AdminWriteOnly: true},

	// egress-proxy.scclabs.dev — namespace egress proxy configuration (workspace/cluster-admin writable).
	{Subchart: "egress-proxy", Feature: "egressProxies", Group: "egress-proxy.scclabs.dev", Version: "v1alpha1", Resource: "egressproxies", Kind: "EgressProxy", Namespaced: true, Writes: true, AdminWriteOnly: true},

	// fileserver.scclabs.dev
	{Subchart: "fileserver", Feature: "fileSession", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers", Kind: "FileServer", Namespaced: true, Writes: true, AdminWriteOnly: true},

	// imgbuild.scclabs.dev
	{Subchart: "imgbuild", Feature: "imageBuilds", OverviewKey: "imagebuilds", CountInOverview: true, Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds", Kind: "ImageBuild", Namespaced: true, Writes: true, Actions: workloadActions},

	// inference.scclabs.dev
	{Subchart: "inference", Feature: "inferences", Group: "inference.scclabs.dev", Version: "v1alpha1", Resource: "clusterinferenceflavors", Kind: "ClusterInferenceFlavor", Writes: true, AdminWriteOnly: true},
	{Subchart: "inference", Feature: "inferences", OverviewKey: "inferencedeployments", CountInOverview: true, Group: "inference.scclabs.dev", Version: "v1alpha1", Resource: "inferencedeployments", Kind: "InferenceDeployment", Namespaced: true, Writes: true, Actions: workloadActions},
	{Subchart: "inference", Feature: "inferences", Group: "inference.scclabs.dev", Version: "v1alpha1", Resource: "inferenceroutes", Kind: "InferenceRoute", Namespaced: true, Writes: true},

	// metering.scclabs.dev — billing/usage records are strictly read-only.
	{Subchart: "metering", Feature: "usage", Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourcemeters", Kind: "ResourceMeter"},
	{Subchart: "metering", Feature: "usage", Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages", Kind: "ResourceUsage", Namespaced: true},
	{Subchart: "metering", Feature: "usage", Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusagesummaries", Kind: "ResourceUsageSummary", Namespaced: true},

	// modeldock.scclabs.dev
	{Subchart: "modeldock", Feature: "models", Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "clustermodelpools", Kind: "ClusterModelPool", Writes: true, AdminWriteOnly: true},
	{Subchart: "modeldock", Feature: "models", Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "clustermodels", Kind: "ClusterModel", Writes: true, AdminWriteOnly: true},
	{Subchart: "modeldock", Feature: "models", OverviewKey: "models", CountInOverview: true, Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "models", Kind: "Model", Namespaced: true, Writes: true},
	{Subchart: "modeldock", Feature: "models", Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "modelsyncjobs", Kind: "ModelSyncJob", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "modeldock", Feature: "models", Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "modelwarmups", Kind: "ModelWarmup", Writes: true, AdminWriteOnly: true},

	// obs.scclabs.dev
	{Subchart: "observability", Feature: "observability", Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "metricstenants", Kind: "MetricsTenant", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "observability", Feature: "observability", Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "metricsviews", Kind: "MetricsView", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "observability", Feature: "observability", Group: "obs.scclabs.dev", Version: "v1alpha1", Resource: "tenantalertrules", Kind: "TenantAlertRule", Namespaced: true, Writes: true},

	// sshgw.scclabs.dev
	{Subchart: "sshgw", Feature: "sshRoutes", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshaccesspolicies", Kind: "SSHAccessPolicy", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "sshgw", Feature: "sshRoutes", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgatewayclasses", Kind: "SSHGatewayClass", Writes: true, AdminWriteOnly: true},
	{Subchart: "sshgw", Feature: "sshRoutes", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways", Kind: "SSHGateway", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "sshgw", Feature: "sshRoutes", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshreferencegrants", Kind: "SSHReferenceGrant", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Subchart: "sshgw", Feature: "sshRoutes", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshroutes", Kind: "SSHRoute", Namespaced: true, Writes: true},

	// training.scclabs.dev
	{Subchart: "training", Feature: "trainTasks", OverviewKey: "traintasks", CountInOverview: true, Group: "training.scclabs.dev", Version: "v1alpha1", Resource: "traintasks", Kind: "TrainTask", Namespaced: true, Writes: true, Actions: workloadActions},

	// voltrash.scclabs.dev
	{Subchart: "voltrash", Feature: "volumeTrash", Group: "voltrash.scclabs.dev", Version: "v1alpha1", Resource: "trashedvolumes", Kind: "TrashedVolume", Namespaced: true, Writes: true},

	// workspace.scclabs.dev — cluster-scoped multi-tenant governance (cluster-admin only).
	{Subchart: "workspace", Feature: "instanceTypes", Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes", Kind: "InstanceType", Writes: true, AdminWriteOnly: true},
	{Subchart: "workspace", Feature: "workspaces", Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools", Kind: "ResourcePool", Writes: true, AdminWriteOnly: true},
	{Subchart: "workspace", Feature: "workspaces", Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces", Kind: "Workspace", Writes: true, AdminWriteOnly: true},
	{Subchart: "workspace", Feature: "workspaces", Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspacetemplates", Kind: "WorkspaceTemplate", Writes: true, AdminWriteOnly: true},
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
