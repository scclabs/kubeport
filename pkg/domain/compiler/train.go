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

package compiler

import (
	"fmt"
	"maps"
	stdpath "path"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

var (
	envNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reservedTrainEnv = map[string]bool{
		"RUN_ID":             true,
		"MASTER_ADDR":        true,
		"MASTER_PORT":        true,
		"WORLD_SIZE":         true,
		"RANK":               true,
		"LOCAL_RANK":         true,
		"PET_NNODES":         true,
		"PET_NODE_RANK":      true,
		"PET_NPROC_PER_NODE": true,
		"PET_MASTER_ADDR":    true,
		"PET_MASTER_PORT":    true,
		"PET_RDZV_BACKEND":   true,
		"PET_RDZV_ENDPOINT":  true,
		"PET_RDZV_ID":        true,
	}
)

// CompileTrainTaskSpec maps a TrainTaskCreateRequest onto the TrainTask CR spec
// while enforcing kp-trainjob-traintask invariants.
//
// The trainjob operator resolves spec.instanceTypeRef and spec.modelMounts
// natively (D2=B), so the gateway passes both through instead of expanding a
// flavor into resources and a ModelCache into its backing claim.
func CompileTrainTaskSpec(
	req *domainv1.TrainTaskCreateRequest,
	pool *ParsedResourcePool,
	queueName string,
) (coreSpec map[string]any, err error) {
	if req == nil {
		return nil, fmt.Errorf("traintask request is required")
	}
	if strings.TrimSpace(req.Image) == "" {
		return nil, fmt.Errorf("traintask image is required")
	}
	var cmd []string
	for _, c := range req.Command {
		if strings.TrimSpace(c) != "" {
			cmd = append(cmd, c)
		}
	}
	if len(cmd) == 0 {
		return nil, fmt.Errorf("traintask command must contain at least one non-empty token")
	}

	envItems, err := compileTrainEnv(req.Env)
	if err != nil {
		return nil, err
	}
	sharedStorage, err := compileSharedStorage(req.Volumes)
	if err != nil {
		return nil, err
	}
	modelMountItems, err := compileTrainModelMounts(req.ModelMounts)
	if err != nil {
		return nil, err
	}

	workers := req.Workers
	if workers <= 0 {
		workers = 1
	}

	coreSpec = map[string]any{
		"image":        strings.TrimSpace(req.Image),
		"command":      stringSliceToAny(cmd),
		"workers":      int64(workers),
		"desiredState": "Running",
	}
	if strings.TrimSpace(req.Description) != "" {
		coreSpec["description"] = strings.TrimSpace(req.Description)
	}
	if strings.TrimSpace(req.WorkingDir) != "" {
		coreSpec["workingDir"] = strings.TrimSpace(req.WorkingDir)
	}
	effectiveQueue := strings.TrimSpace(req.QueueName)
	if effectiveQueue == "" {
		effectiveQueue = queueName
	}
	if effectiveQueue != "" {
		coreSpec["queueName"] = effectiveQueue
	}
	if len(envItems) > 0 {
		coreSpec["env"] = envItems
	}
	if len(sharedStorage) > 0 {
		coreSpec["sharedStorage"] = sharedStorage
	}
	if len(modelMountItems) > 0 {
		coreSpec["modelMounts"] = modelMountItems
	}
	if ft := compileFaultTolerance(req); len(ft) > 0 {
		coreSpec["faultTolerance"] = ft
	}
	if req.TTLSecondsAfterFinished != nil {
		coreSpec["ttlSecondsAfterFinished"] = int64(*req.TTLSecondsAfterFinished)
	}

	maps.Copy(coreSpec, compileTrainUserShape(req, pool))
	return coreSpec, nil
}

// compileTrainUserShape writes the user-owned compute shape: a native flavor
// reference when one is requested, otherwise the explicit resources, plus the
// ResourcePool scheduling contribution (which has no native CR reference).
func compileTrainUserShape(req *domainv1.TrainTaskCreateRequest, pool *ParsedResourcePool) map[string]any {
	spec := map[string]any{}
	if itName := strings.TrimSpace(req.InstanceType); itName != "" {
		// The operator resolves the flavor for resources, gpuType, rdma and
		// scheduling, so no expanded values are written here.
		spec["instanceTypeRef"] = itName
	} else if res := req.Resources; res != nil {
		resMap := map[string]any{"gpusPerWorker": int64(res.GPUs)}
		if res.CPU != "" {
			resMap["cpu"] = res.CPU
		}
		if res.Memory != "" {
			resMap["memory"] = res.Memory
		}
		spec["resources"] = resMap
		if res.GPUModel != "" {
			spec["gpuType"] = res.GPUModel
		}
		if res.RDMA {
			spec["rdma"] = true
		}
	}
	if nodeSel, tols := MergeInstanceTypeScheduling(nil, pool); len(nodeSel) > 0 || len(tols) > 0 {
		if len(nodeSel) > 0 {
			nsAny := make(map[string]any, len(nodeSel))
			for k, v := range nodeSel {
				nsAny[k] = v
			}
			spec["nodeSelector"] = nsAny
		}
		if len(tols) > 0 {
			tAny := make([]any, 0, len(tols))
			for _, t := range tols {
				tAny = append(tAny, t)
			}
			spec["tolerations"] = tAny
		}
	}
	return spec
}

// CompileTrainTask compiles a TrainTaskCreateRequest into one TrainTask object
// whose spec the trainjob operator resolves natively.
func CompileTrainTask(
	ns string,
	req *domainv1.TrainTaskCreateRequest,
	pool *ParsedResourcePool,
	queueName, actor string,
) (*unstructured.Unstructured, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("traintask name is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}
	coreSpec, err := CompileTrainTaskSpec(req, pool, queueName)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(req.Name)
	labels := map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue}
	if itName := strings.TrimSpace(req.InstanceType); itName != "" {
		labels[wellknown.LabelInstanceType] = itName
	}
	if pool != nil && pool.Name != "" {
		labels[wellknown.LabelResourcePool] = pool.Name
	}
	if qn, _ := coreSpec["queueName"].(string); qn != "" {
		labels[wellknown.LabelKueueQueueName] = qn
	}

	var extra map[string]string
	if strings.TrimSpace(req.Runtime) != "" {
		extra = map[string]string{wellknown.AnnotationRuntime: strings.TrimSpace(req.Runtime)}
	}
	ann := buildAnnotationsAny(actor, req.ExternalLabels, extra)

	coreMeta := map[string]any{
		"name":      name,
		"namespace": ns,
		"labels":    labels,
	}
	if len(ann) > 0 {
		coreMeta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "trainjob.scclabs.dev/v1alpha1",
			"kind":       "TrainTask",
			"metadata":   coreMeta,
			"spec":       coreSpec,
		},
	}, nil
}

// CompileTrainTaskGroup compiles a TrainTaskGroup sweep or member batch CR.
func CompileTrainTaskGroup(
	ns string,
	req *domainv1.TrainTaskGroupCreateRequest,
	resolveSpec func(*domainv1.TrainTaskCreateRequest) (map[string]any, error),
	actor string,
) (*unstructured.Unstructured, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("traintaskgroup name is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}
	if req.Template == nil && len(req.Members) == 0 {
		return nil, fmt.Errorf("either template (+ sweep) or members is required")
	}

	spec := map[string]any{}
	if req.MaxParallelism > 0 {
		spec["maxParallelism"] = int64(req.MaxParallelism)
	}
	if req.Template != nil {
		if req.Template.Name == "" {
			req.Template.Name = req.Name
		}
		tplSpec, err := resolveSpec(req.Template)
		if err != nil {
			return nil, fmt.Errorf("template: %w", err)
		}
		spec["template"] = tplSpec
	}
	if req.Sweep != nil {
		if len(req.Sweep.EnvKeys) == 0 || len(req.Sweep.Values) == 0 {
			return nil, fmt.Errorf("sweep requires non-empty envKeys and values")
		}
		vals := map[string]any{}
		for k, list := range req.Sweep.Values {
			vals[k] = stringSliceToAny(list)
		}
		sweep := map[string]any{
			"envKeys": stringSliceToAny(req.Sweep.EnvKeys),
			"values":  vals,
		}
		if req.Sweep.Strategy != "" {
			sweep["strategy"] = req.Sweep.Strategy
		}
		if req.Sweep.MaxTrials > 0 {
			sweep["maxTrials"] = int64(req.Sweep.MaxTrials)
		}
		if req.Sweep.Seed != 0 {
			sweep["seed"] = req.Sweep.Seed
		}
		spec["sweep"] = sweep
	}
	if len(req.Members) > 0 {
		members := make([]any, 0, len(req.Members))
		for i := range req.Members {
			m := req.Members[i]
			if strings.TrimSpace(m.Name) == "" {
				return nil, fmt.Errorf("member[%d] name is required", i)
			}
			mSpec, err := resolveSpec(&m.Spec)
			if err != nil {
				return nil, fmt.Errorf("member %s: %w", m.Name, err)
			}
			members = append(members, map[string]any{
				"name": strings.TrimSpace(m.Name),
				"spec": mSpec,
			})
		}
		spec["members"] = members
	}

	ann := buildAnnotationsAny(actor, req.ExternalLabels, nil)
	meta := map[string]any{
		"name":      strings.TrimSpace(req.Name),
		"namespace": ns,
		"labels":    map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
	}
	if len(ann) > 0 {
		meta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "trainjob.scclabs.dev/v1alpha1",
			"kind":       "TrainTaskGroup",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// CompileBenchmarkSuite compiles a BenchmarkSuite with optional nccl or storage presets.
func CompileBenchmarkSuite(
	ns string,
	req *domainv1.BenchmarkCreateRequest,
	it *ParsedInstanceType,
	pool *ParsedResourcePool,
	queueName, actor string,
) (*unstructured.Unstructured, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("benchmark name is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	image := strings.TrimSpace(req.Image)
	cmd := append([]string(nil), req.Command...)
	switch req.Preset {
	case "nccl":
		if image == "" {
			image = "nvcr.io/nvidia/pytorch:24.09-py3"
		}
		if len(cmd) == 0 {
			cmd = []string{"bash", "-c", "python3 -c 'import torch; print(torch.cuda.device_count())'"}
		}
	case "storage":
		if image == "" {
			image = "ubuntu:24.04"
		}
		if len(cmd) == 0 {
			cmd = []string{"bash", "-c", "dd if=/dev/zero of=/tmp/bench bs=1M count=64 oflag=direct && rm -f /tmp/bench"}
		}
	}
	if image == "" {
		return nil, fmt.Errorf("image is required when preset is not set")
	}

	wc := req.WorkerCounts
	if len(wc) == 0 {
		if req.Nodes > 0 {
			wc = []int{req.Nodes}
		} else {
			wc = []int{1}
		}
	}
	wcAny := make([]any, 0, len(wc))
	for _, n := range wc {
		if n > 0 {
			wcAny = append(wcAny, int64(n))
		}
	}

	sharedStorage, err := compileSharedStorage(req.Volumes)
	if err != nil {
		return nil, err
	}
	envItems, err := compileTrainEnv(req.Env)
	if err != nil {
		return nil, err
	}

	spec := compileTrainResourcesAndScheduling(it, pool, req.Resources)
	delete(spec, "nodeSelector")
	delete(spec, "tolerations")
	spec["image"] = image
	spec["workerCounts"] = wcAny
	if len(cmd) > 0 {
		spec["command"] = stringSliceToAny(cmd)
	}
	if len(envItems) > 0 {
		spec["env"] = envItems
	}
	if len(sharedStorage) > 0 {
		spec["sharedStorage"] = sharedStorage
	}
	effectiveQueue := strings.TrimSpace(req.QueueName)
	if effectiveQueue == "" {
		effectiveQueue = queueName
	}
	if effectiveQueue != "" {
		spec["queueName"] = effectiveQueue
	}

	labels := map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue}
	if it != nil && it.Name != "" {
		labels[wellknown.LabelInstanceType] = it.Name
	}
	ann := buildAnnotationsAny(actor, req.ExternalLabels, nil)
	meta := map[string]any{
		"name":      strings.TrimSpace(req.Name),
		"namespace": ns,
		"labels":    labels,
	}
	if len(ann) > 0 {
		meta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "trainjob.scclabs.dev/v1alpha1",
			"kind":       "BenchmarkSuite",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// ProjectTrainTaskView formats a TrainTask CR into a TrainTaskView DTO.
func ProjectTrainTaskView(obj *unstructured.Unstructured) domainv1.TrainTaskView {
	desc, _, _ := unstructured.NestedString(obj.Object, "spec", "description")
	image, _, _ := unstructured.NestedString(obj.Object, "spec", "image")
	workers, _, _ := unstructured.NestedInt64(obj.Object, "spec", "workers")
	itName, _, _ := unstructured.NestedString(obj.Object, "spec", "instanceTypeRef")
	if itName == "" {
		itName, _, _ = unstructured.NestedString(obj.Object, "spec", "instanceType")
	}
	if itName == "" {
		itName = obj.GetLabels()[wellknown.LabelInstanceType]
	}
	queueName, _, _ := unstructured.NestedString(obj.Object, "spec", "queueName")
	desired, _, _ := unstructured.NestedString(obj.Object, "spec", "desiredState")
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	reason, _, _ := unstructured.NestedString(obj.Object, "status", "reason")
	msg, _, _ := unstructured.NestedString(obj.Object, "status", "message")
	restarts, _, _ := unstructured.NestedInt64(obj.Object, "status", "restartCount")
	runID, _, _ := unstructured.NestedInt64(obj.Object, "status", "runID")
	var createdAt string
	if ts := obj.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}
	return domainv1.TrainTaskView{
		Name:           obj.GetName(),
		Namespace:      obj.GetNamespace(),
		Description:    desc,
		Image:          image,
		Workers:        int(workers),
		InstanceType:   itName,
		QueueName:      queueName,
		DesiredState:   desired,
		Phase:          phase,
		Reason:         reason,
		Message:        msg,
		RestartCount:   int(restarts),
		RunID:          int(runID),
		Conditions:     extractConditionViews(obj),
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(obj.GetAnnotations()),
	}
}

// ProjectTrainTaskGroupView formats a TrainTaskGroup CR into a TrainTaskGroupView DTO.
func ProjectTrainTaskGroupView(obj *unstructured.Unstructured) domainv1.TrainTaskGroupView {
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	total, _, _ := unstructured.NestedInt64(obj.Object, "status", "totalTasks")
	running, _, _ := unstructured.NestedInt64(obj.Object, "status", "runningTasks")
	succeeded, _, _ := unstructured.NestedInt64(obj.Object, "status", "succeededTasks")
	failed, _, _ := unstructured.NestedInt64(obj.Object, "status", "failedTasks")
	queued, _, _ := unstructured.NestedInt64(obj.Object, "status", "queuedTasks")
	var createdAt string
	if ts := obj.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}
	return domainv1.TrainTaskGroupView{
		Name:           obj.GetName(),
		Namespace:      obj.GetNamespace(),
		Phase:          phase,
		TotalTasks:     int(total),
		RunningTasks:   int(running),
		SucceededTasks: int(succeeded),
		FailedTasks:    int(failed),
		QueuedTasks:    int(queued),
		Conditions:     extractConditionViews(obj),
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(obj.GetAnnotations()),
	}
}

// ProjectBenchmarkView formats a BenchmarkSuite CR into a BenchmarkView DTO.
func ProjectBenchmarkView(obj *unstructured.Unstructured) domainv1.BenchmarkView {
	image, _, _ := unstructured.NestedString(obj.Object, "spec", "image")
	itName, _, _ := unstructured.NestedString(obj.Object, "spec", "instanceType")
	if itName == "" {
		itName = obj.GetLabels()[wellknown.LabelInstanceType]
	}
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	curWorkers, _, _ := unstructured.NestedInt64(obj.Object, "status", "currentWorkers")
	bestMetric, _, _ := unstructured.NestedMap(obj.Object, "status", "bestMetric")
	rawCounts, _, _ := unstructured.NestedSlice(obj.Object, "spec", "workerCounts")
	counts := make([]int, 0, len(rawCounts))
	for _, rc := range rawCounts {
		if n, ok := rc.(int64); ok {
			counts = append(counts, int(n))
		}
	}
	var createdAt string
	if ts := obj.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}
	return domainv1.BenchmarkView{
		Name:           obj.GetName(),
		Namespace:      obj.GetNamespace(),
		Image:          image,
		InstanceType:   itName,
		WorkerCounts:   counts,
		Phase:          phase,
		CurrentWorkers: int(curWorkers),
		BestMetric:     bestMetric,
		Conditions:     extractConditionViews(obj),
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(obj.GetAnnotations()),
	}
}

func compileTrainEnv(env []domainv1.EnvVarSpec) ([]any, error) {
	if len(env) == 0 {
		return nil, nil
	}
	out := make([]any, 0, len(env))
	for _, e := range env {
		name := strings.TrimSpace(e.Name)
		if !envNamePattern.MatchString(name) {
			return nil, fmt.Errorf("invalid env variable name %q", e.Name)
		}
		if reservedTrainEnv[name] {
			return nil, fmt.Errorf("env variable %q is reserved by distributed training runtime", name)
		}
		out = append(out, map[string]any{"name": name, "value": e.Value})
	}
	return out, nil
}

func compileSharedStorage(vols []domainv1.VolumeMountSpec) ([]any, error) {
	if len(vols) == 0 {
		return nil, nil
	}
	seenPaths := map[string]bool{}
	out := make([]any, 0, len(vols))
	checkPath := func(mp string) (string, error) {
		p := stdpath.Clean(strings.TrimSpace(mp))
		if !strings.HasPrefix(p, "/") || p == "/" {
			return "", fmt.Errorf("mountPath %q must be an absolute non-root path", mp)
		}
		if strings.Contains(mp, "..") {
			return "", fmt.Errorf("mountPath %q must not contain '..'", mp)
		}
		if seenPaths[p] {
			return "", fmt.Errorf("duplicate mountPath %q", p)
		}
		seenPaths[p] = true
		return p, nil
	}
	for _, v := range vols {
		mp, err := checkPath(v.MountPath)
		if err != nil {
			return nil, err
		}
		item := map[string]any{
			"claimName": strings.TrimSpace(v.Name),
			"mountPath": mp,
			"readOnly":  v.ReadOnly,
		}
		if v.SubPath != "" {
			item["subPath"] = v.SubPath
		}
		out = append(out, item)
	}
	return out, nil
}

// compileTrainModelMounts passes ModelCache references through to the
// operator, which resolves each cache to its backing claim and access mode.
func compileTrainModelMounts(mounts []domainv1.ModelMountSpec) ([]any, error) {
	if len(mounts) == 0 {
		return nil, nil
	}
	seenPaths := map[string]bool{}
	out := make([]any, 0, len(mounts))
	for _, m := range mounts {
		cache := strings.TrimSpace(m.ModelCache)
		if cache == "" {
			return nil, fmt.Errorf("modelMounts[].modelCache is required")
		}
		item := map[string]any{"modelCache": cache}
		if mp := strings.TrimSpace(m.MountPath); mp != "" {
			p := stdpath.Clean(mp)
			if !strings.HasPrefix(p, "/") || p == "/" {
				return nil, fmt.Errorf("modelMounts[].mountPath %q must be an absolute non-root path", m.MountPath)
			}
			if strings.Contains(mp, "..") {
				return nil, fmt.Errorf("modelMounts[].mountPath %q must not contain '..'", m.MountPath)
			}
			if seenPaths[p] {
				return nil, fmt.Errorf("duplicate modelMounts mountPath %q", p)
			}
			seenPaths[p] = true
			item["mountPath"] = p
		}
		if ns := strings.TrimSpace(m.Namespace); ns != "" {
			item["namespace"] = ns
		}
		out = append(out, item)
	}
	return out, nil
}

func compileFaultTolerance(req *domainv1.TrainTaskCreateRequest) map[string]any {
	ft := map[string]any{}
	if req.MaxRetries != nil {
		ft["maxRestarts"] = int64(*req.MaxRetries)
	}
	if req.MaxPreemptions != nil {
		ft["maxPreemptions"] = int64(*req.MaxPreemptions)
	}
	if req.MaxRuntimeSeconds != nil {
		ft["maxRuntimeSeconds"] = int64(*req.MaxRuntimeSeconds)
	}
	if req.QueueTimeoutSeconds != nil {
		ft["queueTimeoutSeconds"] = int64(*req.QueueTimeoutSeconds)
	}
	if req.AutoRestart != nil {
		ft["autoRestart"] = *req.AutoRestart
	}
	return ft
}

func compileTrainResourcesAndScheduling(it *ParsedInstanceType, pool *ParsedResourcePool, explicit *domainv1.ResourceSpec) map[string]any {
	spec := map[string]any{}
	resMap := map[string]any{}
	var gpuType string
	var rdma bool

	if it != nil {
		if it.Name != "" {
			spec["instanceType"] = it.Name
		}
		resMap["cpu"] = fmt.Sprintf("%d", it.CPU)
		resMap["memory"] = it.Memory
		resMap["gpusPerWorker"] = it.GPUs
		gpuType = it.GPUModel
		rdma = it.RDMA
	} else if explicit != nil {
		if explicit.CPU != "" {
			resMap["cpu"] = explicit.CPU
		}
		if explicit.Memory != "" {
			resMap["memory"] = explicit.Memory
		}
		resMap["gpusPerWorker"] = int64(explicit.GPUs)
		gpuType = explicit.GPUModel
		rdma = explicit.RDMA
	}
	if len(resMap) > 0 {
		spec["resources"] = resMap
	}
	if gpuType != "" {
		spec["gpuType"] = gpuType
	}
	if rdma {
		spec["rdma"] = true
	}
	if nodeSel, tols := MergeInstanceTypeScheduling(it, pool); len(nodeSel) > 0 || len(tols) > 0 {
		if len(nodeSel) > 0 {
			nsAny := make(map[string]any, len(nodeSel))
			for k, v := range nodeSel {
				nsAny[k] = v
			}
			spec["nodeSelector"] = nsAny
		}
		if len(tols) > 0 {
			tAny := make([]any, 0, len(tols))
			for _, t := range tols {
				tAny = append(tAny, t)
			}
			spec["tolerations"] = tAny
		}
	}
	return spec
}
