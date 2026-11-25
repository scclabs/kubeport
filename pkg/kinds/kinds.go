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

package kinds

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Kind is one addressable kubeport resource in the cluster.
//
// kp-apiserver keeps this table so `kpctl get devbox` answers consistently
// without rediscovering CRDs on every call, and `kpctl schema` is checked
// against it.
type Kind struct {
	// Name is the lowercase singular used on the command line, e.g. "devbox".
	Name string
	// Kind is the Go/CRD kind, e.g. "DevBox".
	Kind string
	// Group is the API group, e.g. "devbox.scclabs.dev".
	Group string
	// Version is the served version, e.g. "v1alpha1".
	Version string
	// Plural is the API resource name, e.g. "devboxes".
	Plural string
	// Module is the owning controller module directory name, e.g. "devbox".
	Module string
	// Categories lists CRD categories for discovery (e.g. ["kubeport"]).
	Categories []string
	// Namespaced reports whether the object lives in a tenant namespace.
	Namespaced bool
	// ClusterScoped kinds live at cluster scope rather than inside a tenant
	// workspace namespace.
	ClusterScoped bool
	// Aliases are alternate spellings accepted by the API.
	Aliases []string
}

// APIResource returns the dynamic-client address.
func (k *Kind) APIResource() string { return k.Plural + "." + k.Group }

// GVKString is "group/version/Kind".
func (k *Kind) GVKString() string { return k.Group + "/" + k.Version + "/" + k.Kind }

// Kinds is the complete table. Adding a CRD here is what makes it addressable
// through kp-apiserver; a kind absent from this table is invisible to kpctl.
var Kinds = []Kind{
	// Workspace tenancy.
	{Name: "workspace", Kind: "Workspace", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "workspaces", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"ws"}},
	{Name: "instancetype", Kind: "InstanceType", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "instancetypes", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"flavor", "it"}},
	{Name: "resourcepool", Kind: "ResourcePool", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "resourcepools", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"pool", "rp"}},
	{Name: "sshkey", Kind: "SSHKey", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "sshkeys", Module: "workspace", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"key", "sk"}},
	{Name: "queue", Kind: "Queue", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "queues", Module: "workspace", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"q"}},
	{Name: "wallet", Kind: "WorkspaceWallet", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "workspacewallets", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"wallets"}},
	{Name: "wallettransaction", Kind: "WalletTransaction", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "wallettransactions", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"wtx", "transaction"}},
	{Name: "resourcepoolorder", Kind: "ResourcePoolOrder", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "resourcepoolorders", Module: "workspace", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"order", "po"}},

	// Dev machines.
	{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Module: "devbox", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"db"}},

	// Images.
	{Name: "image", Kind: "ClusterImage", Group: "image.scclabs.dev", Version: "v1alpha1", Plural: "clusterimages", Module: "image", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"clusterimage", "climage", "ci"}},
	{Name: "imageregistry", Kind: "ImageRegistry", Group: "image.scclabs.dev", Version: "v1alpha1", Plural: "imageregistries", Module: "image", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"reg", "registry"}},
	{Name: "imagerepository", Kind: "ImageRepository", Group: "image.scclabs.dev", Version: "v1alpha1", Plural: "imagerepositories", Module: "image", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"repo"}},
	{Name: "imagebuild", Kind: "ImageBuild", Group: "image.scclabs.dev", Version: "v1alpha1", Plural: "imagebuilds", Module: "image", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"build", "ib"}},

	// Storage.
	{Name: "clouddisk", Kind: "CloudDisk", Group: "storage.scclabs.dev", Version: "v1alpha1", Plural: "clouddisks", Module: "storage", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"disk"}},
	{Name: "sharedvolume", Kind: "SharedVolume", Group: "storage.scclabs.dev", Version: "v1alpha1", Plural: "sharedvolumes", Module: "storage", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"volume", "sv"}},
	{Name: "publicdata", Kind: "PublicData", Group: "storage.scclabs.dev", Version: "v1alpha1", Plural: "publicdata", Module: "storage", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"publicdatas", "pd"}},
	{Name: "objectmount", Kind: "ObjectMount", Group: "storage.scclabs.dev", Version: "v1alpha1", Plural: "objectmounts", Module: "storage", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"bucket", "om"}},

	// Catalog.
	{Name: "model", Kind: "Model", Group: "catalog.scclabs.dev", Version: "v1alpha1", Plural: "models", Module: "catalog", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"mdl"}},
	{Name: "modelversion", Kind: "ModelVersion", Group: "catalog.scclabs.dev", Version: "v1alpha1", Plural: "modelversions", Module: "catalog", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"mv", "modelv"}},
	{Name: "dataset", Kind: "Dataset", Group: "catalog.scclabs.dev", Version: "v1alpha1", Plural: "datasets", Module: "catalog", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"ds"}},
	{Name: "datasetversion", Kind: "DatasetVersion", Group: "catalog.scclabs.dev", Version: "v1alpha1", Plural: "datasetversions", Module: "catalog", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"dv", "dsv"}},

	// Training and inference.
	{Name: "trainjob", Kind: "TrainJob", Group: "train.scclabs.dev", Version: "v1alpha1", Plural: "trainjobs", Module: "train", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"job", "tj"}},
	{Name: "trainjobgroup", Kind: "TrainJobGroup", Group: "train.scclabs.dev", Version: "v1alpha1", Plural: "trainjobgroups", Module: "train", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"tjg"}},
	{Name: "benchmarksuite", Kind: "BenchmarkSuite", Group: "train.scclabs.dev", Version: "v1alpha1", Plural: "benchmarksuites", Module: "train", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"benchmark", "bs"}},
	// There is no TrainSweep object: a sweep is a field of TrainJobGroup
	// (spec.sweep), so listing it here would advertise a kind no cluster can
	// serve and every request for it would 404.
	{Name: "inferservice", Kind: "InferService", Group: "infer.scclabs.dev", Version: "v1alpha1", Plural: "inferservices", Module: "infer", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"infer", "serve", "isvc"}},

	// Reinforcement learning.
	{Name: "rljob", Kind: "RLJob", Group: "rl.scclabs.dev", Version: "v1alpha1", Plural: "rljobs", Module: "rl", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"rlj"}},

	// Sandboxes.
	{Name: "sandboxpool", Kind: "SandboxPool", Group: "sandbox.scclabs.dev", Version: "v1alpha1", Plural: "sandboxpools", Module: "sandbox", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"sp"}},
	{Name: "sandbox", Kind: "Sandbox", Group: "sandbox.scclabs.dev", Version: "v1alpha1", Plural: "sandboxes", Module: "sandbox", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"sbx"}},
	{Name: "sandboxclaim", Kind: "SandboxClaim", Group: "sandbox.scclabs.dev", Version: "v1alpha1", Plural: "sandboxclaims", Module: "sandbox", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"claim", "sc"}},

	// Access & Network.
	{Name: "sshgateway", Kind: "SSHGateway", Group: "gateway.scclabs.dev", Version: "v1alpha1", Plural: "sshgateways", Module: "gateway", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"sshgw"}},
	{Name: "sshroute", Kind: "SSHRoute", Group: "gateway.scclabs.dev", Version: "v1alpha1", Plural: "sshroutes", Module: "gateway", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"route", "sshrt"}},
	{Name: "httpgateway", Kind: "HTTPGateway", Group: "gateway.scclabs.dev", Version: "v1alpha1", Plural: "httpgateways", Module: "gateway", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"httpgw"}},
	{Name: "gatewayroute", Kind: "GatewayRoute", Group: "gateway.scclabs.dev", Version: "v1alpha1", Plural: "gatewayroutes", Module: "gateway", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"gwrt", "httproute"}},
	{Name: "networkaccesspolicy", Kind: "NetworkAccessPolicy", Group: "gateway.scclabs.dev", Version: "v1alpha1", Plural: "networkaccesspolicies", Module: "gateway", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"nap", "netacl", "acl"}},

	// Metering.
	{Name: "billingrule", Kind: "BillingRule", Group: "metering.scclabs.dev", Version: "v1alpha1", Plural: "billingrules", Module: "metering", Categories: []string{"kubeport"}, ClusterScoped: true, Aliases: []string{"br"}},
	{Name: "usagerecord", Kind: "UsageRecord", Group: "metering.scclabs.dev", Version: "v1alpha1", Plural: "usagerecords", Module: "metering", Categories: []string{"kubeport"}, Namespaced: true, Aliases: []string{"ur"}},
}

var kindIndex = func() map[string]Kind {
	idx := make(map[string]Kind, len(Kinds)*3)
	for _, k := range Kinds {
		idx[k.Name] = k
		idx[strings.ToLower(k.Kind)] = k
		idx[k.Plural] = k
		for _, a := range k.Aliases {
			idx[a] = k
		}
	}
	return idx
}()

// LookupKind resolves a user-supplied name, alias or plural.
func LookupKind(name string) (Kind, error) {
	if k, ok := kindIndex[strings.ToLower(strings.TrimSpace(name))]; ok {
		return k, nil
	}
	known := make([]string, 0, len(Kinds))
	for i := range Kinds {
		known = append(known, Kinds[i].Name)
	}
	sort.Strings(known)
	return Kind{}, fmt.Errorf("unknown kind %q; known kinds: %s", name, strings.Join(known, ", "))
}

// GVR returns the dynamic-client address of a kind.
func GVR(k *Kind) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: k.Group, Version: k.Version, Resource: k.Plural}
}

// LookupGVK resolves a Kind by GVR pieces, used by the generic object routes.
func LookupGVK(group, version, plural string) (Kind, error) {
	for i := range Kinds {
		if Kinds[i].Group == group && Kinds[i].Version == version && Kinds[i].Plural == plural {
			return Kinds[i], nil
		}
	}
	return Kind{}, fmt.Errorf("unknown resource %s/%s/%s", group, version, plural)
}
