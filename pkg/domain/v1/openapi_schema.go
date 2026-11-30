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

package v1

import (
	"reflect"
	"strings"
)

// DomainComponentSchemas emits JSON Schema 2020-12 component definitions for all
// strongly typed KubePort domain request and response DTOs.
func DomainComponentSchemas() map[string]any {
	types := []any{
		CapabilitiesResponse{},
		PlatformDefaults{},
		ResourceSpec{},
		EnvVarSpec{},
		VolumeMountSpec{},
		ModelMountSpec{},
		ConditionView{},
		WorkspaceCreateRequest{},
		WorkspaceView{},
		InstanceTypeView{},
		StorageClassView{},
		StorageClassListResponse{},
		VolumeCreateRequest{},
		VolumeUpdateRequest{},
		VolumeExpandRequest{},
		VolumeView{},
		VolumeSummary{},
		VolumeListResponse{},
		FileSessionRequest{},
		FileSessionResponse{},
		DevBoxCreateRequest{},
		DevBoxResizeRequest{},
		DevBoxCommitRequest{},
		DevBoxCommitView{},
		DevBoxView{},
		ImageBuildCreateRequest{},
		ImageBuildView{},
		ModelView{},
		ModelCacheRequest{},
		ModelRegisterRequest{},
		ModelExportRequest{},
		ModelExportView{},
		TrainTaskCreateRequest{},
		TrainTaskView{},
		TrainTaskGroupCreateRequest{},
		TrainTaskGroupView{},
		TrainTaskTrialView{},
		BenchmarkCreateRequest{},
		BenchmarkView{},
		InferenceCreateRequest{},
		InferenceScaleRequest{},
		InferenceRolloutRequest{},
		InferenceView{},
		UsageQueryResponse{},
		DiagnoseResponse{},
	}
	out := make(map[string]any, len(types))
	seen := make(map[reflect.Type]bool, len(types))
	for _, sample := range types {
		rt := reflect.TypeOf(sample)
		collectSchema(rt, out, seen)
	}
	return out
}

func collectSchema(t reflect.Type, defs map[string]any, seen map[reflect.Type]bool) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{
			"type":  "array",
			"items": collectSchema(t.Elem(), defs, seen),
		}
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface {
			return map[string]any{"type": "object", "additionalProperties": true}
		}
		return map[string]any{
			"type":                 "object",
			"additionalProperties": collectSchema(t.Elem(), defs, seen),
		}
	case reflect.Struct:
		name := t.Name()
		if name == "" {
			return structSchema(t, defs, seen)
		}
		if !seen[t] {
			seen[t] = true
			defs[name] = structSchema(t, defs, seen)
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	default:
		return map[string]any{}
	}
}

func structSchema(t reflect.Type, defs map[string]any, seen map[reflect.Type]bool) map[string]any {
	props := map[string]any{}
	var required []string

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		jsonTag := f.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		parts := strings.Split(jsonTag, ",")
		fieldName := parts[0]
		if fieldName == "" {
			fieldName = f.Name
		}
		omitempty := false
		for _, opt := range parts[1:] {
			if opt == "omitempty" || opt == "omitzero" {
				omitempty = true
			}
		}
		if !omitempty && f.Type.Kind() != reflect.Pointer {
			required = append(required, fieldName)
		}
		prop := collectSchema(f.Type, defs, seen)
		if d := describeField(t.Name(), f.Name); d != "" {
			if _, has := prop["description"]; !has {
				prop["description"] = d
			}
		}
		if enumRaw := strings.TrimSpace(f.Tag.Get("enum")); enumRaw != "" {
			if _, isRef := prop["$ref"]; !isRef {
				prop["enum"] = strings.Split(enumRaw, ",")
			}
		}
		props[fieldName] = prop
	}

	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// commonFieldDescriptions documents fields whose meaning is the same across
// every DTO. Type-scoped entries in fieldDescriptions win over these.
var commonFieldDescriptions = map[string]string{
	"name":           "Resource name (DNS-1123 label, unique within the namespace).",
	"namespace":      "Target Kubernetes namespace.",
	"displayName":    "Human-friendly display name.",
	"image":          "Container image reference.",
	"instanceType":   "Compute flavor from /v1/instancetypes; omit when resources are set explicitly.",
	"resourcePool":   "Physical resource pool constraint.",
	"resources":      "Explicit CPU/memory/GPU request when instanceType is omitted.",
	"preemptible":    "Allow preemption by higher-priority workloads.",
	"volumes":        "Namespace PVC mounts bound into the workload.",
	"modelMounts":    "ModelCache artifacts mounted into the workload.",
	"env":            "Container environment variables.",
	"command":        "Container entrypoint command.",
	"args":           "Container entrypoint arguments.",
	"queueName":      "Kueue LocalQueue used for admission.",
	"externalLabels": "Additional labels projected onto the composed Kubernetes objects.",
	"phase":          "Observed lifecycle phase.",
	"message":        "Human-readable status detail.",
	"conditions":     "Kubernetes-style status conditions.",
	"createdAt":      "RFC3339 creation timestamp.",
	"size":           "Storage request, such as 100Gi.",
	"storageClass":   "StorageClass for the backing PVC.",
	"replicas":       "Desired replica count.",
	"workers":        "Distributed worker count.",
}

// fieldDescriptions maps "Type.Field" to a precise field description. Only
// fields whose semantics are not obvious need an entry.
var fieldDescriptions = map[string]string{
	"WorkspaceCreateRequest.sharedVolume":   "Default shared volume created with the workspace.",
	"WorkspaceCreateRequest.trashRetention": "How long trashed volumes are retained before purge.",
	"WorkspaceCreateRequest.deletionPolicy": "Keep or delete namespace data when the workspace is deleted.",
	"WorkspaceCreateRequest.maxPods":        "ResourceQuota cap on pods in the workspace namespace.",
	"WorkspaceCreateRequest.maxStorageGiB":  "ResourceQuota cap on storage requests in GiB.",
	"WorkspaceView.clusterQueue":            "Kueue ClusterQueue backing this workspace.",
	"WorkspaceView.localQueue":              "Kueue LocalQueue created in the workspace namespace.",
	"WorkspaceView.sharedVolume":            "Name of the workspace's default shared volume.",
	"WorkspaceView.allocatedGPUs":           "GPU allocation per resource pool.",

	"InstanceTypeView.cpu":              "CPU request per replica.",
	"InstanceTypeView.memory":           "Memory request per replica.",
	"InstanceTypeView.gpus":             "GPUs per replica.",
	"InstanceTypeView.gpuModel":         "GPU model name.",
	"InstanceTypeView.rdma":             "Whether the flavor provides RDMA networking.",
	"InstanceTypeView.schedulableCount": "Real-time number of slots that can start now.",

	"StorageClassView.supportedAccessModes": "Access modes this class can provision; ReadWriteMany marks shared filesystems.",
	"StorageClassView.defaultAccessMode":    "Access mode applied when a volume omits accessMode.",
	"StorageClassView.usableFor":            "Workload purposes this class supports: data, rootdisk, modelcache.",
	"StorageClassView.isDefaultBlock":       "Default class for block/root-disk volumes.",
	"StorageClassView.isDefaultShared":      "Default class for shared FileServer volumes.",
	"StorageClassView.allowVolumeExpansion": "Whether :expand is supported by the backing CSI driver.",

	"VolumeCreateRequest.accessMode":         "PVC access mode; defaults to the selected StorageClass default.",
	"VolumeCreateRequest.exposeInFileServer": "Mount the volume into the namespace FileServer; rejected for ReadWriteOnce.",
	"VolumeUpdateRequest.exposeInFileServer": "Mount or unmount the volume on FileServer/default.",
	"VolumeView.state":                       "active or trashed.",
	"VolumeView.requestedSize":               "Latest storage request submitted to the PVC.",
	"VolumeView.capacity":                    "Capacity currently provisioned by the CSI driver.",
	"VolumeView.resizing":                    "True while the requested size exceeds the provisioned capacity.",
	"VolumeView.volumeBindingMode":           "Binding mode of the backing StorageClass.",
	"VolumeView.reclaimPolicy":               "Reclaim policy of the backing StorageClass.",
	"VolumeView.mountedBy":                   "Active workloads currently mounting this volume.",
	"VolumeView.referencedBy":                "Stopped or finished workloads and data artifacts still referencing this volume.",
	"VolumeView.conditions":                  "PVC status conditions, including FileSystemResizePending.",
	"VolumeView.trashedAt":                   "When the volume was moved to the recycle bin.",
	"VolumeView.purgeAfter":                  "When VolTrash will permanently delete the volume.",
	"VolumeSummary.activeCapacityGiB":        "Provisioned capacity of active volumes.",
	"VolumeSummary.trashedCapacityGiB":       "Capacity still held by volumes in the recycle bin.",
	"VolumeSummary.quotaLimitGiB":            "Effective namespace storage quota, when one exists.",
	"VolumeSummary.quotaRemainingGiB":        "Remaining namespace storage quota.",

	"FileSessionRequest.scope":        "Granted FileServer scope.",
	"FileSessionRequest.ttlSeconds":   "Requested session lifetime in seconds.",
	"FileSessionResponse.url":         "FileServer WebDAV endpoint.",
	"FileSessionResponse.accessToken": "Short-lived Ed25519 STS JWT for WebDAV.",
	"FileSessionResponse.mounts":      "Volumes exposed at this endpoint.",

	"DevBoxCreateRequest.rootDisk":            "Overlay root disk size, StorageClass, and post-stop retention.",
	"DevBoxCreateRequest.ssh":                 "SSH access and SSHRoute projection settings.",
	"DevBoxCreateRequest.ports":               "HTTP/gRPC ports projected as Gateway API routes.",
	"DevBoxCreateRequest.idleShutdownMinutes": "Stop the DevBox after this many idle minutes.",
	"DevBoxCreateRequest.maxRuntimeHours":     "Maximum running hours before automatic stop.",
	"DevBoxResizeRequest.resources":           "Explicit resources replacing the InstanceType.",
	"DevBoxCommitRequest.repository":          "Target OCI repository for the snapshot.",
	"DevBoxCommitRequest.tag":                 "Snapshot tag.",
	"DevBoxCommitRequest.prewarm":             "Prewarm the snapshot on all feasible nodes.",
	"DevBoxView.powerState":                   "Requested power state such as Running or Stopped.",
	"DevBoxView.startingStep":                 "Current startup stage while the pod initializes.",
	"DevBoxView.podName":                      "Owned Pod name used by :logs and :exec.",
	"DevBoxView.sshCommand":                   "Ready-to-run SSH command for this DevBox.",
	"DevBoxView.rootDisk":                     "Bound root disk PVC and retention policy.",
	"DevBoxView.endpoints":                    "Published northbound URLs.",

	"ImageBuildCreateRequest.outputImage":          "Fully qualified output image reference.",
	"ImageBuildCreateRequest.credentialsSecretRef": "Registry credential secret reference.",
	"ImageBuildCreateRequest.git":                  "Git source used by BuildKit.",
	"ImageBuildCreateRequest.prewarm":              "Prewarm the built image on nodes.",
	"ImageBuildView.digest":                        "Built image digest.",
	"ImageBuildView.images":                        "All image references produced by the build.",

	"ModelView.repository":               "OCI repository holding the artifact.",
	"ModelView.versionTag":               "Artifact version tag.",
	"ModelView.artifactType":             "FullWeight, LoRAAdapter, or DraftModel.",
	"ModelView.cacheState":               "ModelCache warmup state as seen by workloads.",
	"ModelView.mountSpec":                "Resolved zero-copy mount location.",
	"ModelRegisterRequest.ociDigest":     "Immutable OCI digest of the published artifact.",
	"ModelExportRequest.sourceVolume":    "PVC volume whose files are exported.",
	"ModelExportRequest.includePatterns": "Glob patterns of files to include.",
	"ModelExportRequest.excludePatterns": "Glob patterns of files to skip.",
	"ModelCacheRequest.strategy":         "Cache storage strategy.",
	"ModelCacheRequest.enableP2P":        "Enable peer-to-peer cache distribution.",

	"TrainTaskCreateRequest.workers":                 "Number of distributed workers.",
	"TrainTaskCreateRequest.maxRetries":              "Maximum retries after failure.",
	"TrainTaskCreateRequest.maxPreemptions":          "Maximum preemptions before the task fails.",
	"TrainTaskCreateRequest.maxRuntimeSeconds":       "Wall-clock runtime cap.",
	"TrainTaskCreateRequest.queueTimeoutSeconds":     "Maximum time waiting in the Kueue queue.",
	"TrainTaskCreateRequest.autoRestart":             "Restart the task automatically after failure.",
	"TrainTaskCreateRequest.ttlSecondsAfterFinished": "Garbage-collect the finished task after this delay.",
	"TrainTaskView.desiredState":                     "Requested power state such as Running or Stopped.",
	"TrainTaskView.restartCount":                     "Number of restarts observed.",
	"TrainTaskGroupCreateRequest.maxParallelism":     "Maximum trials running at once.",
	"TrainTaskGroupCreateRequest.template":           "TrainTask template applied to every trial.",
	"TrainTaskGroupCreateRequest.sweep":              "Hyperparameter search definition.",
	"TrainTaskGroupView.trials":                      "Child trials and their phases.",
	"BenchmarkCreateRequest.preset":                  "Preset benchmark definition.",
	"BenchmarkCreateRequest.workerCounts":            "Worker-count sweep points.",
	"BenchmarkView.bestMetric":                       "Best observed metric per key.",

	"InferenceCreateRequest.engine":               "Serving engine such as vllm or sglang.",
	"InferenceCreateRequest.replicas":             "Initial replica count.",
	"InferenceCreateRequest.tensorParallelSize":   "Tensor-parallel degree.",
	"InferenceCreateRequest.pipelineParallelSize": "Pipeline-parallel degree.",
	"InferenceCreateRequest.topologyMode":         "Placement topology for the inference workers.",
	"InferenceCreateRequest.autoscaling":          "KEDA autoscaling policy.",
	"InferenceCreateRequest.route":                "Projected ModelRoute settings.",
	"InferenceCreateRequest.rateLimit":            "Projected TokenRateLimitPolicy settings.",
	"InferenceCreateRequest.loraAdapters":         "Projected LoRABinding adapters.",
	"InferenceView.url":                           "Public inference endpoint URL.",
	"InferenceView.desiredReplicas":               "Requested replica count.",
	"InferenceView.readyReplicas":                 "Replicas currently ready to serve.",
	"InferenceView.eppServiceEndpoint":            "Endpoint picker service endpoint.",
	"InferenceScaleRequest.replicas":              "Target replica count.",
	"InferenceRolloutRequest.strategy":            "Rollout strategy.",
	"InferenceRolloutRequest.canaryWeight":        "Canary traffic percentage.",

	"UsageQueryResponse.groupBy":          "Bucket dimension: workload, kind, or instanceType.",
	"UsageQueryResponse.totals":           "Aggregated metrics over the window.",
	"UsageBucket.metrics":                 "Metrics for this bucket.",
	"DiagnoseResponse.queue":              "Kueue admission diagnosis.",
	"DiagnoseResponse.pods":               "Owned pods and container state.",
	"DiagnoseResponse.events":             "Recent Warning events on the workload tree.",
	"DiagnoseResponse.hints":              "Suggested remediation steps.",
	"PodDiagnosis.containers":             "Container-level state and crash logs.",
	"ContainerDiagnosis.previousCrashLog": "Tail of the previous container instance's logs.",
}

// describeField returns the description for a struct field, preferring the
// type-scoped entry and falling back to the shared one.
func describeField(typeName, fieldName string) string {
	if d, ok := fieldDescriptions[typeName+"."+fieldName]; ok {
		return d
	}
	return commonFieldDescriptions[fieldName]
}
