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

import "strings"

type curatedCRDExample struct {
	name      string
	labels    map[string]any
	spec      map[string]any
	patchSpec map[string]any
	jsonPatch []map[string]any
}

// curatedExamples provides realistic, first-time-user-friendly examples for
// every pinned CRD in contracts/crds/. Before being emitted in OpenAPI 3.1,
// ExampleObject prunes any field absent from the active CRD schema (including
// live cluster schema overrides) and auto-fills any new required fields.
var curatedExamples = map[string]curatedCRDExample{
	"clusterdatasetpools": {
		name: "shared-datasets",
		spec: map[string]any{
			"displayName": "Shared Datasets Pool",
			"capacity":    "1Ti",
			"namespaceSelector": map[string]any{
				"matchLabels": map[string]any{"kubeport.scclabs.dev/dataset-access": "enabled"},
			},
			"source": map[string]any{
				"nfs": map[string]any{"server": "nfs.internal", "path": "/exports/datasets"},
			},
		},
		patchSpec: map[string]any{"displayName": "Shared Datasets Pool (Updated)"},
	},
	"clusterdatasets": {
		name: "imagenet-1k",
		spec: map[string]any{
			"displayName":    "ImageNet-1K",
			"poolRef":        "shared-datasets",
			"defaultVersion": "v1",
			"versions":       []any{map[string]any{"version": "v1", "state": "Ready"}},
		},
		patchSpec: map[string]any{"defaultVersion": "v2"},
	},
	"datasets": {
		name: "fine-tune-corpus",
		spec: map[string]any{
			"displayName":    "Fine-tune Corpus",
			"poolRef":        "shared-datasets",
			"defaultVersion": "v1",
			"versions":       []any{map[string]any{"version": "v1", "state": "Ready"}},
		},
		patchSpec: map[string]any{"defaultVersion": "v2"},
	},
	"devboxes": {
		name: "pytorch-dev",
		// Workspace namespaces admit a DevBox only with an InstanceType and a
		// Kueue queue (workspace ValidatingAdmissionPolicy); the InstanceType
		// supplies CPU, memory and GPU, so spec.resources stays unset.
		labels: map[string]any{
			"workspace.scclabs.dev/instance-type": "gpu-5090-1x",
			"kueue.x-k8s.io/queue-name":           "ondemand",
		},
		spec: map[string]any{
			"displayName":  "PyTorch Dev",
			"image":        "nvcr.io/nvidia/pytorch:25.08-py3",
			"desiredState": "Running",
			"rootDisk":     map[string]any{"size": "40Gi"},
		},
		patchSpec: map[string]any{"desiredState": "Stopped"},
		jsonPatch: []map[string]any{{"op": "replace", "path": "/spec/desiredState", "value": "Stopped"}},
	},
	"devboxcommits": {
		name: "pytorch-dev-v1",
		spec: map[string]any{
			"devBoxName": "pytorch-dev",
			"destination": map[string]any{
				"repository": "team-a/pytorch-dev",
				"tags":       []any{"v1"},
			},
		},
	},
	"devboxoperations": {
		name: "pytorch-dev-restart",
		spec: map[string]any{
			"devBoxName": "pytorch-dev",
			"type":       "Restart",
		},
	},
	"devboxtemplates": {
		name: "pytorch-gpu-standard",
		spec: map[string]any{
			"displayName": "PyTorch GPU Standard",
			"description": "Pre-configured PyTorch development environment with 40Gi root disk",
			"defaults": map[string]any{
				"image":    "nvcr.io/nvidia/pytorch:25.08-py3",
				"rootDisk": map[string]any{"size": "40Gi"},
			},
		},
		patchSpec: map[string]any{"displayName": "PyTorch GPU Standard (Updated)"},
	},
	"imageprewarms": {
		name: "prewarm-pytorch",
		spec: map[string]any{
			"image":          "nvcr.io/nvidia/pytorch:25.08-py3",
			"maxConcurrency": 4,
		},
		patchSpec: map[string]any{"maxConcurrency": 8},
	},
	"fileservers": {
		name: "default",
		spec: map[string]any{
			"authMode":    "External",
			"idleTimeout": "30m",
		},
		patchSpec: map[string]any{"idleTimeout": "60m"},
	},
	"imagebuilds": {
		name: "build-vllm-env",
		spec: map[string]any{
			"destination": map[string]any{
				"repository": "team-a/vllm-env",
				"tags":       []any{"v1"},
			},
			"source": map[string]any{
				"baseImage": "nvcr.io/nvidia/pytorch:25.08-py3",
				"script":    "pip install --no-cache-dir vllm",
			},
		},
	},
	"inferenceservices": {
		name: "qwen3-8b",
		spec: map[string]any{
			"displayName":     "Qwen3 8B",
			"instanceTypeRef": "gpu-5090-1x",
			"desiredState":    "Running",
			"engine": map[string]any{
				"type":        "vllm",
				"image":       "vllm/vllm-openai:v0.8.5",
				"maxModelLen": 8192,
			},
			"modelRef": map[string]any{"name": "qwen3-8b"},
		},
		patchSpec: map[string]any{"desiredState": "Stopped"},
		jsonPatch: []map[string]any{{"op": "replace", "path": "/spec/desiredState", "value": "Stopped"}},
	},
	"lorabindings": {
		name: "qwen3-sft-lora",
		spec: map[string]any{
			"adapterArtifactRef":   map[string]any{"name": "qwen3-lora-v1"},
			"exposedModelName":     "qwen3-8b-sft",
			"targetBaseServiceRef": map[string]any{"name": "qwen3-8b"},
		},
	},
	"modelroutes": {
		name: "qwen3-route",
		spec: map[string]any{
			"modelName": "qwen3-8b",
			"backends": []any{
				map[string]any{"serviceRef": map[string]any{"name": "qwen3-8b"}, "weight": 100},
			},
		},
		patchSpec: map[string]any{
			"backends": []any{
				map[string]any{"serviceRef": map[string]any{"name": "qwen3-8b"}, "weight": 80},
				map[string]any{"serviceRef": map[string]any{"name": "qwen3-8b-canary"}, "weight": 20},
			},
		},
	},
	"rolloutchannels": {
		name: "qwen3-rl-rollout",
		spec: map[string]any{
			"trainTaskRef":      map[string]any{"name": "sft-qwen3-8b"},
			"rolloutServiceRef": map[string]any{"name": "qwen3-8b"},
		},
	},
	"tokenratelimitpolicies": {
		name: "default-token-limit",
		spec: map[string]any{
			"targetGatewayRef": map[string]any{"name": "inference-gateway"},
			"tiers": []any{
				map[string]any{
					"name": "standard",
					"limitsPerUser": map[string]any{
						"requestsPerMinute": 60,
						"tokensPerMinute":   100000,
					},
				},
			},
		},
	},
	"resourcemeters": {
		name: "cluster-default",
		spec: map[string]any{
			"windowDuration":     "1h",
			"collectionInterval": "1m",
			"retentionPeriod":    "168h",
			"selector": map[string]any{
				"resourceTypes": []any{"Pod", "PersistentVolumeClaim"},
			},
		},
	},
	"resourceusages": {
		name: "usage-2026-12-01",
		spec: map[string]any{
			"meterRef":    "cluster-default",
			"resourceRef": map[string]any{"kind": "Pod", "name": "pytorch-dev"},
			"workloadRef": map[string]any{"kind": "DevBox", "name": "pytorch-dev"},
			"windowStart": "2026-12-01T00:00:00Z",
			"windowEnd":   "2026-12-01T01:00:00Z",
		},
	},
	"resourceusagesummaries": {
		name: "summary-2026-12-01",
		spec: map[string]any{
			"meterRef":    "cluster-default",
			"windowStart": "2026-12-01T00:00:00Z",
			"windowEnd":   "2026-12-02T00:00:00Z",
			"groupBy":     []any{"Workload"},
			"workloadRef": map[string]any{"kind": "DevBox", "name": "pytorch-dev"},
		},
	},
	"clustermodelpools": {
		name: "public-models",
		spec: map[string]any{
			"displayName":       "Public Shared Model Pool",
			"purpose":           "Public",
			"capacity":          "10Ti",
			"namespaceSelector": map[string]any{},
			"source": map[string]any{
				"nfs": map[string]any{
					"server": "10.0.0.10",
					"path":   "/exports/models/published",
				},
			},
		},
		patchSpec: map[string]any{"displayName": "Public Shared Model Pool (NVMe)"},
	},
	"clustermodels": {
		name: "qwen3-8b",
		spec: map[string]any{
			"displayName":    "Qwen3 8B",
			"poolRef":        "public-models",
			"artifactType":   "FullWeight",
			"category":       "LLM",
			"defaultVersion": "v1.0",
			"versions":       []any{map[string]any{"version": "v1.0", "state": "Ready"}},
		},
		patchSpec: map[string]any{"defaultVersion": "v1.1"},
	},
	"models": {
		name: "team-qwen-lora",
		spec: map[string]any{
			"displayName":    "Team Qwen LoRA",
			"poolRef":        "public-models",
			"artifactType":   "LoRAAdapter",
			"category":       "LLM",
			"defaultVersion": "v1.0",
			"versions":       []any{map[string]any{"version": "v1.0", "state": "Ready"}},
		},
		patchSpec: map[string]any{"defaultVersion": "v1.1"},
	},
	"modelsyncjobs": {
		name: "sync-qwen3-8b",
		spec: map[string]any{
			"modelName":   "qwen3-8b",
			"displayName": "Qwen3 8B",
			"poolRef":     "public-models",
			"version":     "v1.0",
			"source": map[string]any{
				"provider": "HuggingFace",
				"repoID":   "Qwen/Qwen3-8B",
			},
			"rwVolumeSource": map[string]any{
				"nfs": map[string]any{"server": "10.0.0.10", "path": "/exports/models/published"},
			},
		},
		patchSpec: map[string]any{"ttlSecondsAfterFinished": 3600},
	},
	"modelwarmups": {
		name: "warmup-qwen3-8b",
		spec: map[string]any{
			"namespace": "kubeport-system",
			"mode":      "PageCache",
			"modelRef": map[string]any{
				"kind":    "ClusterModel",
				"name":    "qwen3-8b",
				"version": "v1.0",
			},
		},
		patchSpec: map[string]any{"ttlSecondsAfterFinished": 600},
	},
	"sshgatewayclasses": {
		name: "default-ssh",
		spec: map[string]any{
			"controllerName": "sshgw.scclabs.dev/gateway-controller",
			"description":    "Default SSH gateway class",
		},
	},
	"sshgateways": {
		name: "team-ssh-gw",
		spec: map[string]any{
			"gatewayClassName": "default-ssh",
			"listeners": []any{
				map[string]any{"name": "ssh", "port": 2222},
			},
		},
	},
	"sshroutes": {
		name: "pytorch-dev-ssh",
		spec: map[string]any{
			"parentRefs": []any{map[string]any{"name": "team-ssh-gw"}},
			"rules": []any{
				map[string]any{
					"matches":        []any{map[string]any{"username": "dev"}},
					"authorizedKeys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleKey user@laptop"},
					"backendRefs":    []any{map[string]any{"name": "pytorch-dev", "port": 22, "username": "dev"}},
				},
			},
		},
	},
	"sshaccesspolicies": {
		name: "office-allowlist",
		spec: map[string]any{
			"mode": "AllowList",
			"allowedCIDRs": []any{
				map[string]any{"cidr": "10.0.0.0/8", "comment": "Corporate VPN"},
			},
		},
		patchSpec: map[string]any{"disabled": true},
	},
	"sshreferencegrants": {
		name: "allow-shared-ssh",
		spec: map[string]any{
			"from": []any{
				map[string]any{"group": "sshgw.scclabs.dev", "kind": "SSHRoute", "namespace": "team-ops"},
			},
			"to": []any{
				map[string]any{"group": "", "kind": "Service", "name": "pytorch-dev"},
			},
		},
	},
	"benchmarksuites": {
		name: "nccl-allreduce",
		spec: map[string]any{
			"workerCounts": []any{1, 2},
			"template": map[string]any{
				"image":           "nvcr.io/nvidia/pytorch:25.08-py3",
				"instanceTypeRef": "gpu-5090-1x",
				"command":         []any{"all_reduce_perf", "-b", "8", "-e", "1G", "-f", "2"},
			},
		},
	},
	"traintaskgroups": {
		name: "hpo-lr-sweep",
		spec: map[string]any{
			"maxParallelism": 2,
			"template": map[string]any{
				"image":   "nvcr.io/nvidia/pytorch:25.08-py3",
				"command": []any{"python", "train.py"},
			},
			"sweep": map[string]any{
				"envKeys": []any{"LR"},
				"values":  map[string]any{"LR": []any{"1e-4", "3e-4"}},
			},
		},
		patchSpec: map[string]any{"suspend": true},
	},
	"traintasks": {
		name: "sft-qwen3-8b",
		spec: map[string]any{
			"description":     "LoRA SFT on Qwen3-8B",
			"image":           "nvcr.io/nvidia/pytorch:25.08-py3",
			"instanceTypeRef": "gpu-5090-1x",
			"command":         []any{"torchrun", "--nproc_per_node=1", "train.py"},
		},
		patchSpec: map[string]any{"suspend": true},
	},
	"trashedvolumes": {
		name: "pvc-12345678",
		spec: map[string]any{
			"accessModes":      []any{"ReadWriteOnce"},
			"capacity":         "100Gi",
			"claimName":        "datasets",
			"expireAt":         "2026-12-06T00:00:00Z",
			"restore":          false,
			"storageClassName": "block-nvme",
			"trashedAt":        "2026-12-05T00:00:00Z",
			"volumeName":       "pvc-12345678",
		},
		patchSpec: map[string]any{"restore": true},
		jsonPatch: []map[string]any{{"op": "replace", "path": "/spec/restore", "value": true}},
	},
	"instancetypes": {
		name: "gpu-5090-1x",
		spec: map[string]any{
			"displayName": "RTX 5090 1x",
			"cpu":         "16",
			"memory":      "64Gi",
			"gpu":         1,
			"gpuModel":    "5090",
			"rdma": map[string]any{
				"mode": "IB",
				"resources": map[string]any{
					"rdma/ib": 1,
				},
			},
		},
		patchSpec: map[string]any{"displayName": "RTX 5090 1x (RDMA)"},
	},
	"namespaceaccesses": {
		name: "team-a",
		spec: map[string]any{
			"subjects": []any{
				map[string]any{"name": "alice", "role": "runner"},
			},
		},
		patchSpec: map[string]any{"delegateIssuance": true},
	},
	"namespacenetworks": {
		name: "team-a",
		spec: map[string]any{
			"isolateCrossWorkspace": true,
			"egressMode":            "AllowAll",
		},
		patchSpec: map[string]any{
			"egressMode":         "Allowlist",
			"egressAllowDomains": []any{"*.huggingface.co"},
		},
	},
	"namespaceobservabilities": {
		name: "default",
		spec: map[string]any{
			"grafanaRole": "Viewer",
		},
		patchSpec: map[string]any{"rotateID": "2026-12-05"},
	},
	"metricstenants": {
		name: "default",
		spec: map[string]any{
			"grafana": map[string]any{
				"defaultRole":    "Viewer",
				"deletionPolicy": "Retain",
			},
		},
		patchSpec: map[string]any{"rotateID": "2026-12-05"},
	},
	"metricsviews": {
		name: "org-readonly",
		spec: map[string]any{
			"namespaces": []any{"team-a", "team-b"},
			"grafana": map[string]any{
				"enabled":        true,
				"defaultRole":    "Viewer",
				"deletionPolicy": "Retain",
			},
		},
		patchSpec: map[string]any{"suspend": true},
	},
	"tenantalertrules": {
		name: "gpu-high-temp",
		spec: map[string]any{
			"interval": "1m",
			"groups": []any{
				map[string]any{
					"name": "gpu-health",
					"rules": []any{
						map[string]any{
							"alert": "GPUHighTemperature",
							"expr":  "DCGM_FI_DEV_GPU_TEMP > 85",
							"for":   "5m",
						},
					},
				},
			},
		},
		patchSpec: map[string]any{"interval": "2m"},
	},
	"namespacequotas": {
		name: "team-a",
		spec: map[string]any{
			"quota": map[string]any{
				"maxCPU":     "64",
				"maxMemory":  "256Gi",
				"maxStorage": "1Ti",
			},
		},
		patchSpec: map[string]any{"suspend": true},
	},
	"namespacequeues": {
		name: "team-a",
		spec: map[string]any{
			"defaultQueue":        "ondemand",
			"defaultInstanceType": "gpu-5090-1x",
			"instanceTypePolicy":  "Optional",
			"resourcePools":       []any{"pool-5090"},
			"guarantees": []any{
				map[string]any{
					"gpuModel":         "5090",
					"rdma":             true,
					"guaranteedGPUs":   4,
					"borrowLimitGPUs":  4,
					"lendingLimitGPUs": 4,
				},
			},
			"spot": map[string]any{"enabled": true},
		},
		patchSpec: map[string]any{"suspend": true},
	},
	"namespaceregistries": {
		name: "default",
		spec: map[string]any{
			"attachToDefaultSA": true,
			"deletionPolicy":    "Retain",
			"pushSecret":        "None",
		},
		patchSpec: map[string]any{"pushSecret": "SameNamespace"},
	},
	"namespacestorages": {
		name: "team-a",
		spec: map[string]any{
			"storagePools": []any{"ceph-fs"},
			"volumes": []any{
				map[string]any{
					"name":             "shared-work",
					"size":             "100Gi",
					"storageClassName": "ceph-fs",
					"accessMode":       "ReadWriteMany",
				},
			},
		},
		patchSpec: map[string]any{"storagePools": []any{"ceph-fs", "block-nvme"}},
	},
	"resourcepools": {
		name: "pool-5090",
		spec: map[string]any{
			"displayName":  "RTX 5090 Pool",
			"gpuModel":     "5090",
			"rdma":         true,
			"nodeSelector": map[string]any{"gpu.scclabs.dev/model": "5090"},
		},
		patchSpec: map[string]any{"displayName": "RTX 5090 Production Pool"},
	},
	"workspaces": {
		name: "team-a",
		spec: map[string]any{
			"displayName":   "Team A",
			"resourcePools": []any{"pool-5090"},
		},
		patchSpec: map[string]any{"displayName": "Team A (AI Lab)"},
	},
	"workspacetemplates": {
		name: "gpu-standard",
		spec: map[string]any{
			"displayName": "GPU Standard Tier",
			"description": "Default quota and network baseline for GPU workspaces",
			"defaults": map[string]any{
				"quota": map[string]any{
					"maxCPU":     "64",
					"maxMemory":  "256Gi",
					"maxGPUs":    8,
					"maxStorage": "1Ti",
				},
				"network": map[string]any{
					"isolateCrossWorkspace": true,
					"egressMode":            "AllowAll",
				},
			},
		},
		patchSpec: map[string]any{"displayName": "GPU Standard Tier (Updated)"},
	},
}

// PatchExampleObject returns a realistic merge-patch example for c (filtered
// against c.Schema so removed fields are never suggested).
func PatchExampleObject(c *CRDContract) map[string]any {
	if c == nil {
		return nil
	}
	specSchema := crdSpecSchema(c)
	if cur, ok := curatedExamples[c.Plural]; ok && len(cur.patchSpec) > 0 {
		pruned := pruneToSchema(cloneAnyMap(cur.patchSpec), specSchema)
		if len(pruned) > 0 {
			return map[string]any{"spec": pruned}
		}
	}
	return map[string]any{
		"metadata": map[string]any{
			"labels": map[string]any{"env": "dev"},
		},
	}
}

// JSONPatchExample returns a realistic RFC 6902 JSON Patch array example for c.
func JSONPatchExample(c *CRDContract) []map[string]any {
	if c != nil {
		if cur, ok := curatedExamples[c.Plural]; ok && len(cur.jsonPatch) > 0 {
			return cur.jsonPatch
		}
	}
	return []map[string]any{
		{"op": "add", "path": "/metadata/labels/env", "value": "dev"},
	}
}

func crdSpecSchema(c *CRDContract) map[string]any {
	if c == nil || c.Schema == nil {
		return nil
	}
	props, _ := c.Schema["properties"].(map[string]any)
	if props == nil {
		return nil
	}
	specSchema, _ := props["spec"].(map[string]any)
	return specSchema
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneAnyMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = cloneAnyValue(item)
		}
		return cp
	default:
		return v
	}
}

// pruneToSchema removes any keys from obj that are not declared in schema's
// properties (when schema declares an explicit properties map), recurses into
// array items, and drops values whose Go kind conflicts with the schema type,
// ensuring curated examples never emit fields removed or changed by a newer
// live CRD schema.
func pruneToSchema(obj, schema map[string]any) map[string]any {
	if obj == nil || schema == nil {
		return obj
	}
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return obj
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		childSchema, allowed := props[k].(map[string]any)
		if !allowed {
			continue
		}
		if pruned, ok := pruneValueToSchema(v, childSchema); ok {
			out[k] = pruned
		}
	}
	return out
}

func pruneValueToSchema(v any, schema map[string]any) (any, bool) {
	if schema == nil {
		return v, true
	}
	typ, _ := schema["type"].(string)
	switch val := v.(type) {
	case map[string]any:
		if typ != "" && typ != "object" {
			return nil, false
		}
		return pruneToSchema(val, schema), true
	case []any:
		if typ != "" && typ != "array" {
			return nil, false
		}
		itemSchema, _ := schema["items"].(map[string]any)
		if itemSchema == nil {
			return val, true
		}
		pruned := make([]any, 0, len(val))
		for _, item := range val {
			if p, ok := pruneValueToSchema(item, itemSchema); ok {
				pruned = append(pruned, p)
			}
		}
		return pruned, true
	default:
		if typ == "object" || typ == "array" {
			return nil, false
		}
		return v, true
	}
}

// semanticStringExample synthesizes a realistic fallback string based on the
// field name when a newly added required field is not yet in curatedExamples.
func semanticStringExample(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "image"):
		return "nvcr.io/nvidia/pytorch:25.08-py3"
	case strings.Contains(low, "memory"):
		return "64Gi"
	case low == "cpu":
		return "8"
	case strings.Contains(low, "size") || strings.Contains(low, "capacity") || strings.Contains(low, "storage"):
		return "50Gi"
	case strings.Contains(low, "timeout") || strings.Contains(low, "duration") || strings.Contains(low, "interval") || strings.Contains(low, "period"):
		return "30m"
	case strings.Contains(low, "digest"):
		return "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	case strings.Contains(low, "repo"):
		return "team-a/demo"
	case strings.Contains(low, "tag") || strings.Contains(low, "version"):
		return "v1"
	case strings.Contains(low, "path"):
		return "/workspace"
	case strings.Contains(low, "url") || strings.Contains(low, "endpoint"):
		return "https://example.internal"
	case strings.Contains(low, "namespace"):
		return "team-a"
	case strings.Contains(low, "instancetype"):
		return "gpu-5090-1x"
	default:
		return "example-" + low
	}
}
