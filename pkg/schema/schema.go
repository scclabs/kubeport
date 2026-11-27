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

// Package schema is the machine-readable description of every kubeport kind.
//
// It lives in pkg/ rather than cli/ because three consumers need the same
// answer: `kpctl schema` for an agent authoring a manifest, the MCP server for
// its tool descriptions, and `kp-apiserver`'s OpenAPI document for anything speaking
// HTTP. A second copy would drift, and the drift would reach the caller who is
// least able to notice it.
package schema

import (
	"sort"
	"strings"

	"github.com/scclabs/kubeport/pkg/kinds"
)

// SchemaEntry documents one kind for agents and --help-json consumers.
type SchemaEntry struct {
	// Kind, APIVersion and Scope let an agent emit a complete object.
	Kind       string `json:"kind" yaml:"kind"`
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Scope      string `json:"scope" yaml:"scope"`
	// Spec maps every settable field to its type and required marker.
	Spec map[string]FieldDoc `json:"spec" yaml:"spec"`
	// Example is a minimal valid object.
	Example any `json:"example,omitempty" yaml:"example,omitempty"`
}

// FieldDoc is one field's documentation row.
type FieldDoc struct {
	Type     string   `json:"type" yaml:"type"`
	Required bool     `json:"required,omitempty" yaml:"required,omitempty"`
	Enum     []string `json:"enum,omitempty" yaml:"enum,omitempty"`
	Note     string   `json:"note,omitempty" yaml:"note,omitempty"`
}

var catalog = map[string]SchemaEntry{
	"devbox": {
		Kind: "DevBox", APIVersion: "devbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":           {Type: "string", Note: "owning tenant workspace (defaults to metadata.namespace)"},
			"displayName":         {Type: "string"},
			"image":               {Type: "string", Note: "container image reference (defaults to cluster default devbox ClusterImage)"},
			"instanceType":        {Type: "string", Note: "compute flavor (defaults to smallest compatible CPU InstanceType)"},
			"resourcePool":        {Type: "string", Note: "target ResourcePool (auto-selected or routed via queue when omitted)"},
			"queue":               {Type: "string", Note: "optional Kueue LocalQueue (defaults to managed ondemand queue; spot is rejected)"},
			"priority":            {Type: "string", Note: "optional PriorityClassName override (defaults to kp-devbox)"},
			"systemDiskGiB":       {Type: "integer", Note: "persistent OverlayFS disk size in GiB (defaults to InstanceType or 100); may only grow"},
			"storageClassName":    {Type: "string", Note: "StorageClass backing the persistent system disk PVC"},
			"persistWorkspace":    {Type: "boolean", Note: "mount system disk subPath workspace at /workspace (defaults to true)"},
			"shmRatio":            {Type: "string", Note: "fraction of memory for /dev/shm (0..1, defaults to 0.5, floor 64Mi)"},
			"volumes":             {Type: "[]object", Note: "items {kind?: sharedVolume|publicData|cloudDisk|pvc, name, mountPath?, subPath?, readOnly?}"},
			"command":             {Type: "[]string"},
			"args":                {Type: "[]string"},
			"env":                 {Type: "map[string]string"},
			"extraPorts":          {Type: "[]integer"},
			"sshEnabled":          {Type: "boolean", Note: "enable built-in SSH server on port 22 (defaults to true)"},
			"sshPublicKeys":       {Type: "[]string", Note: "additional OpenSSH public keys merged with workspace authorized keys"},
			"suspend":             {Type: "boolean"},
			"idleShutdownMinutes": {Type: "integer", Note: "auto-suspend after inactivity in minutes (default 30; 0 disables)"},
		},
		Example: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBox",
			"metadata": map[string]any{
				"name":      "example-devbox",
				"namespace": "default",
			},
			"spec": map[string]any{
				"workspace": "default",
			},
		},
	},
	"trainjob": {
		Kind: "TrainJob", APIVersion: "train.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":                     {Type: "string", Required: true},
			"displayName":                   {Type: "string"},
			"framework":                     {Type: "string", Required: true, Enum: []string{"DDP", "MPI", "Ray", "Torchrun"}},
			"image":                         {Type: "string", Required: true},
			"resourcePool":                  {Type: "string", Required: true},
			"queue":                         {Type: "string", Note: "optional Kueue LocalQueue (multi-node jobs emit Kueue PodGroup annotations)"},
			"instanceType":                  {Type: "string", Required: true},
			"priority":                      {Type: "string", Note: "optional PriorityClassName (typically infer > devbox > train)"},
			"workers":                       {Type: "integer", Required: true, Note: "defaults to 1; 1..4096, larger values are refused at create"},
			"command":                       {Type: "[]string", Required: true},
			"args":                          {Type: "[]string"},
			"env":                           {Type: "map[string]string"},
			"rdma":                          {Type: "boolean", Note: "required for multi-node all-reduce"},
			"suspend":                       {Type: "boolean"},
			"volumes":                       {Type: "[]object"},
			"checkpoint":                    {Type: "object"},
			"maxRuntimeSeconds":             {Type: "integer"},
			"maxRetries":                    {Type: "integer"},
			"preemptible":                   {Type: "boolean", Note: "runs as opportunistic Spot workload (kp-spot-opportunistic priority, spot billing) on elastic or borrowable pools"},
			"terminationGracePeriodSeconds": {Type: "integer", Note: "graceful SIGTERM checkpoint window (defaults to tidal pool gracePeriodSeconds on Tidal pools)"},
		},
	},
	"inferservice": {
		Kind: "InferService", APIVersion: "infer.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":        {Type: "string", Required: true},
			"displayName":      {Type: "string"},
			"image":            {Type: "string", Required: true},
			"model":            {Type: "string", Note: "catalog Model name"},
			"modelVersion":     {Type: "string", Note: "catalog ModelVersion name"},
			"resourcePool":     {Type: "string", Required: true},
			"queue":            {Type: "string", Note: "optional Kueue LocalQueue (supported for standalone pods and LeaderWorkerSet)"},
			"instanceType":     {Type: "string", Required: true},
			"priority":         {Type: "string", Note: "optional PriorityClassName (typically infer > devbox > train)"},
			"replicas":         {Type: "integer", Required: true, Note: "0 stops billing"},
			"distributed":      {Type: "object"},
			"command":          {Type: "[]string"},
			"args":             {Type: "[]string"},
			"env":              {Type: "map[string]string"},
			"port":             {Type: "integer"},
			"ports":            {Type: "[]object"},
			"servePath":        {Type: "string"},
			"probes":           {Type: "object"},
			"allowPreemptible": {Type: "boolean", Note: "opt in to Spot/preemptible resource pools"},
			"autoscaling":      {Type: "object"},
			"schedule":         {Type: "object"},
			"rollout":          {Type: "object"},
			"paused":           {Type: "boolean"},
			"llmRouting":       {Type: "object", Note: "enable optional GAIE InferencePool + EPP semantic routing"},
			"isolatedPods":     {Type: "[]string", Note: "pod names cordoned out of serving Services (serving=false) without restart"},
			"volumes":          {Type: "[]object"},
			"sshPublicKeys":    {Type: "[]string"},
		},
	},
	"rljob": {
		Kind: "RLJob", APIVersion: "rl.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":                     {Type: "string", Required: true},
			"displayName":                   {Type: "string"},
			"framework":                     {Type: "string", Required: true, Enum: []string{"verl", "openrlhf", "custom-ray"}},
			"algorithm":                     {Type: "string", Enum: []string{"grpo", "ppo", "dpo", "agentic"}},
			"rollout":                       {Type: "object", Required: true},
			"environment":                   {Type: "object", Note: "{sandboxPool, concurrency, rewardServiceURL, maxStepsPerEpisode}"},
			"trainer":                       {Type: "object", Required: true},
			"sharedVolumeName":              {Type: "string"},
			"datasetVersion":                {Type: "string"},
			"modelVersion":                  {Type: "string"},
			"maxRuntimeSeconds":             {Type: "integer"},
			"suspend":                       {Type: "boolean"},
			"preemptible":                   {Type: "boolean", Note: "runs as opportunistic Spot workload (kp-spot-opportunistic priority, spot billing) on elastic or borrowable pools"},
			"queue":                         {Type: "string", Note: "optional Kueue LocalQueue absorbing this RL job's quota"},
			"maxRetries":                    {Type: "integer", Note: "automatic failure retry budget (separate from preemption and tidal pauses)"},
			"terminationGracePeriodSeconds": {Type: "integer", Note: "graceful SIGTERM checkpoint window on rollout/trainer pods"},
		},
		Example: map[string]any{
			"apiVersion": "rl.scclabs.dev/v1alpha1",
			"kind":       "RLJob",
			"metadata":   map[string]any{"name": "example-rljob", "namespace": "default"},
			"spec": map[string]any{
				"workspace": "default",
				"framework": "verl",
				"algorithm": "grpo",
				"rollout": map[string]any{
					"image":        "registry.example.com/kubeport/vllm:latest",
					"resourcePool": "default",
					"instanceType": "example-instance",
					"replicas":     1,
				},
				"trainer": map[string]any{
					"image":        "registry.example.com/kubeport/verl:latest",
					"resourcePool": "default",
					"instanceType": "example-instance",
					"nodes":        1,
				},
			},
		},
	},
	"sandboxpool": {
		Kind: "SandboxPool", APIVersion: "sandbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":         {Type: "string"},
			"displayName":       {Type: "string"},
			"image":             {Type: "string", Required: true},
			"runtimeClassName":  {Type: "string", Enum: []string{"gvisor", "kata", "runc-rootless"}},
			"warmPoolSize":      {Type: "integer", Required: true},
			"maxPoolSize":       {Type: "integer", Required: true},
			"instanceType":      {Type: "string", Required: true},
			"defaultTTLSeconds": {Type: "integer", Note: "defaults to 1800"},
			"networkMode":       {Type: "string", Enum: []string{"none", "egress-allowlist", "egress-open"}},
			"egressAllowlist":   {Type: "[]string"},
			"resourcePool":      {Type: "string"},
			"idleSnapshot":      {Type: "boolean"},
			"env":               {Type: "map[string]string"},
		},
	},
	"sandboxclaim": {
		Kind: "SandboxClaim", APIVersion: "sandbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"pool":           {Type: "string", Required: true},
			"workspace":      {Type: "string", Required: true},
			"ttlSeconds":     {Type: "integer", Note: "0 falls back to the pool default"},
			"env":            {Type: "map[string]string"},
			"waitPolicy":     {Type: "string", Enum: []string{"Immediate", "WaitForWarm"}},
			"bootstrapFiles": {Type: "map[string]string"},
			"command":        {Type: "[]string"},
			"released":       {Type: "boolean"},
		},
	},
	"workspace": {
		Kind: "Workspace", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":   {Type: "string", Required: true},
			"cohort":        {Type: "string", Note: "ComputeCohort / Kueue cohort name (defaults to root-gpu-pool when present)"},
			"resourcePools": {Type: "[]string", Note: "shared physical ResourcePool allowlist for explicit spec.resourcePool or SharedDevBox (empty = all shared pools)"},
			"quota":         {Type: "object", Note: "{maxPods, maxStorageGiB, maxDedicatedGateways (0 unlimited, -1 disables)}"},
			"storagePools":  {Type: "[]string", Note: "allowed StorageClassNames for CloudDisk, SharedVolume, and DevBox storageClassName (empty = all)"},
			"suspend":       {Type: "boolean", Note: "freezes all workloads (pods=0) while preserving storage"},
			"network":       {Type: "object", Note: "{egressMode (AllowAll|Allowlist|Blocklist|DenyAll), egressAllowCIDRs, egressAllowDomains, egressDenyCIDRs, isolateCrossWorkspace (default true), ingressAllowCIDRs, ingressDenyCIDRs, gatewayAccessMode (Shared|Dedicated)}"},
			"managedQueues": {Type: "boolean", Note: "auto-manages ondemand and spot Queues from ComputeCohort & ComputeQuotas (defaults to true when cohort/quotas active)"},
			"computeQuotas": {Type: "[]object", Note: "logical GPU guarantees, borrowingLimit, and lendingLimit per (gpuModel, rdma)"},
			"spotQuota":     {Type: "object", Note: "{enabled, allowTidal, allowIaaSSpot, borrowLimitByFlavor}"},
		},
	},
	"instancetype": {
		Kind: "InstanceType", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":      {Type: "string"},
			"cpu":              {Type: "integer", Required: true},
			"memory":           {Type: "string", Required: true, Note: `quantity such as "64Gi"`},
			"gpu":              {Type: "integer", Note: "omit for CPU-only flavors"},
			"gpuType":          {Type: "string"},
			"gpuMemoryGiB":     {Type: "integer"},
			"ephemeralStorage": {Type: "string", Note: `quantity such as "100Gi"`},
			"systemDiskGiB":    {Type: "integer"},
			"cpuSetPinning":    {Type: "boolean"},
			"rdma":             {Type: "boolean"},
			"nodeSelector":     {Type: "map[string]string"},
			"toleration":       {Type: "object"},
			"isResourceSpec":   {Type: "boolean", Note: "true marks whole-node max slices used by ResourcePools"},
		},
	},
	"sshkey": {
		Kind: "SSHKey", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"owner":     {Type: "string", Required: true, Note: "key owner identifier, e.g. alice@acme"},
			"publicKey": {Type: "string", Required: true, Note: "one authorized_keys line, e.g. \"ssh-ed25519 AAAA... alice@laptop\""},
			"type":      {Type: "string", Enum: []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com"}, Note: "derived from the key body when omitted"},
			"comment":   {Type: "string"},
		},
	},
	"clusterimage": {
		Kind: "ClusterImage", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":              {Type: "string", Required: true},
			"image":                    {Type: "string", Required: true},
			"scopes":                   {Type: "[]string", Enum: []string{"devbox", "train", "infer", "rl", "sandbox"}},
			"category":                 {Type: "string"},
			"description":              {Type: "string"},
			"warmup":                   {Type: "object", Note: "enabled pre-pulls the image on matching nodes"},
			"registries":               {Type: "[]string"},
			"defaultEntrypoint":        {Type: "[]string"},
			"defaultCommand":           {Type: "[]string"},
			"recommendedInstanceTypes": {Type: "[]string"},
		},
	},
	"imagebuild": {
		Kind: "ImageBuild", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":      {Type: "string", Required: true},
			"mode":           {Type: "string", Required: true, Enum: []string{"BuildKit", "Snapshot", "Import", "Commit", "BaseImageScript"}},
			"targetImage":    {Type: "string", Required: true},
			"registry":       {Type: "string"},
			"baseImage":      {Type: "string"},
			"buildScript":    {Type: "string"},
			"buildContext":   {Type: "object"},
			"sourceRef":      {Type: "string", Note: "devbox name for Snapshot / Commit modes"},
			"instanceType":   {Type: "string"},
			"replicateTo":    {Type: "[]string"},
			"platform":       {Type: "string"},
			"timeoutSeconds": {Type: "integer"},
		},
	},
}

var schemaAliases = map[string]string{
	"image": "clusterimage",
}

// Known returns the sorted schema keys.
func Known() []string {
	out := make([]string, 0, len(catalog))
	for k := range catalog {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ExampleFor returns the minimal example of a kind, used by MCP tools and `kpctl schema --example`.
func ExampleFor(kind string) (any, bool) {
	e, ok := Lookup(kind)
	if !ok || e.Example == nil {
		return nil, false
	}
	return e.Example, true
}

// Lookup returns the entry for a kind by its lowercase name, alias, or plural.
func Lookup(kind string) (SchemaEntry, bool) {
	key := strings.ToLower(strings.TrimSpace(kind))
	if k, err := kinds.LookupKind(key); err == nil {
		key = strings.ToLower(k.Kind)
	} else if canonical, ok := schemaAliases[key]; ok {
		key = canonical
	}
	e, ok := catalog[key]
	return e, ok
}

// buildMinimalExample constructs a minimal valid manifest from a SchemaEntry's
// required fields when no explicit Example was hand-written.
func buildMinimalExample(e SchemaEntry) map[string]any {
	spec := map[string]any{}
	keys := make([]string, 0, len(e.Spec))
	for k := range e.Spec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		doc := e.Spec[k]
		if !doc.Required {
			continue
		}
		spec[k] = exampleValue(k, doc)
	}
	meta := map[string]any{"name": "example-" + strings.ToLower(e.Kind)}
	if e.Scope == "Namespaced" {
		meta["namespace"] = "default"
	}
	return map[string]any{
		"apiVersion": e.APIVersion,
		"kind":       e.Kind,
		"metadata":   meta,
		"spec":       spec,
	}
}

func exampleValue(field string, doc FieldDoc) any {
	if len(doc.Enum) > 0 {
		if strings.HasPrefix(doc.Type, "[]") {
			return []string{doc.Enum[0]}
		}
		return doc.Enum[0]
	}
	switch doc.Type {
	case "integer":
		return 1
	case "boolean":
		return false
	case "[]string":
		if field == "command" {
			return []string{"torchrun", "train.py"}
		}
		return []string{"example"}
	case "[]integer":
		return []int{1}
	case "[]object":
		return []map[string]any{{}}
	case "object":
		return map[string]any{}
	case "map[string]string":
		return map[string]string{"key": "value"}
	case "map[string]integer":
		return map[string]int{"key": 1}
	default:
		switch field {
		case "workspace":
			return "default"
		case "memory":
			return "64Gi"
		case "size":
			return "100Gi"
		case "windowStart":
			return "2026-01-01T00:00:00Z"
		case "quantity":
			return "1.0"
		case "publicKey":
			return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample user@host"
		case "image", "targetImage":
			return "registry.example.com/kubeport/base:latest"
		case "endpoint":
			return "https://s3.example.com"
		case "host":
			return "gateway.example.com"
		default:
			return "example-" + field
		}
	}
}

// SpecTypes maps a schema key to its spec struct name, so the catalog and the
// API types can be checked against each other in one place. The boundary test
// asserts every key here has a schema entry; keep the two in step.
var SpecTypes = map[string]string{
	"devbox":        "DevBoxSpec",
	"trainjob":      "TrainJobSpec",
	"inferservice":  "InferServiceSpec",
	"rljob":         "RLJobSpec",
	"sandboxpool":   "SandboxPoolSpec",
	"sandboxclaim":  "SandboxClaimSpec",
	"workspace":     "WorkspaceSpec",
	"computecohort": "ComputeCohortSpec",
	"instancetype":  "InstanceTypeSpec",
	"sshkey":        "SSHKeySpec",
	"clusterimage":  "ClusterImageSpec",
	"imagebuild":    "ImageBuildSpec",

	"benchmarksuite":      "BenchmarkSuiteSpec",
	"clouddisk":           "CloudDiskSpec",
	"dataset":             "DatasetSpec",
	"datasetversion":      "DatasetVersionSpec",
	"gatewayroute":        "GatewayRouteSpec",
	"httpgateway":         "HTTPGatewaySpec",
	"imageregistry":       "ImageRegistrySpec",
	"imagerepository":     "ImageRepositorySpec",
	"model":               "ModelSpec",
	"modelversion":        "ModelVersionSpec",
	"networkaccesspolicy": "NetworkAccessPolicySpec",
	"objectmount":         "ObjectMountSpec",
	"publicdata":          "PublicDataSpec",
	"queue":               "QueueSpec",
	"resourcepool":        "ResourcePoolSpec",
	"sandbox":             "SandboxSpec",
	"sharedvolume":        "SharedVolumeSpec",
	"sshgateway":          "SSHGatewaySpec",
	"sshroute":            "SSHRouteSpec",
	"trainjobgroup":       "TrainJobGroupSpec",
	"usagerecord":         "UsageRecordSpec",
}
