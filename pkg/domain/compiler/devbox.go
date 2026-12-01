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
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// DevBoxBundle holds the split-fieldManager objects compiled for a DevBox.
type DevBoxBundle struct {
	Core         *unstructured.Unstructured
	InstanceType *unstructured.Unstructured
}

// CompileDevBox compiles a DevBoxCreateRequest into split SSA objects
// (Core + InstanceType).
func CompileDevBox(
	ns string,
	req *domainv1.DevBoxCreateRequest,
	it *ParsedInstanceType,
	pool *ParsedResourcePool,
	sshKeys []string,
	defaults *domainv1.PlatformDefaults,
	actor string,
) (*DevBoxBundle, error) {
	if req == nil {
		return nil, fmt.Errorf("devbox request is required")
	}
	if strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("devbox name is required")
	}
	if strings.TrimSpace(req.Image) == "" {
		return nil, fmt.Errorf("devbox image is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	var rootDisk domainv1.DevBoxRootDiskSpec
	if req.RootDisk != nil {
		rootDisk = *req.RootDisk
	}
	rootDiskSize := strings.TrimSpace(rootDisk.Size)
	if rootDiskSize == "" && defaults != nil {
		rootDiskSize = strings.TrimSpace(defaults.DevBoxDefaultRootDiskSize)
	}
	if rootDiskSize == "" {
		if it != nil && it.SystemDiskGiB > 0 {
			rootDiskSize = fmt.Sprintf("%dGi", it.SystemDiskGiB)
		} else {
			rootDiskSize = "50Gi"
		}
	}
	rootDiskSC := strings.TrimSpace(rootDisk.StorageClassName)
	if rootDiskSC == "" && defaults != nil {
		rootDiskSC = firstNonEmptyString(defaults.DevBoxRootDiskStorageClass, defaults.StorageClass)
	}
	if rootDiskSC == "" {
		return nil, fmt.Errorf("rootDisk.storageClassName is required when no default cluster StorageClass exists")
	}

	rootDiskSpec := map[string]any{
		"size":             rootDiskSize,
		"storageClassName": rootDiskSC,
	}
	// Leaving retention and persistWorkspace unset keeps the devbox CRD defaults
	// (15 days retention, /workspace persistence on) authoritative.
	if rootDisk.RetentionDaysAfterStop != nil {
		rootDiskSpec["retentionDaysAfterStop"] = int64(*rootDisk.RetentionDaysAfterStop)
	}

	labels := map[string]any{
		wellknown.LabelManagedBy: wellknown.ManagedByValue,
	}
	if it != nil && it.Name != "" {
		labels[wellknown.LabelInstanceType] = it.Name
	}
	if pool != nil && pool.Name != "" {
		labels[wellknown.LabelResourcePool] = pool.Name
	}

	annotations := map[string]string{}
	if actor != "" {
		annotations[wellknown.AnnotationCreatedBy] = actor
	}
	annotations = wellknown.ApplyExternalLabels(annotations, req.ExternalLabels)

	// DevBox volumes are namespace PVCs. Model weights are mounted through the
	// same volumes path; DevBox deliberately has no model-mount sugar.
	volumesList := make([]any, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volName := wellknown.SanitizeName(v.Name)
		if volName == "" {
			volName = wellknown.SanitizeName(v.MountPath)
		}
		volumesList = append(volumesList, map[string]any{
			"name":      volName,
			"mountPath": v.MountPath,
			"readOnly":  v.ReadOnly,
			"persistentVolumeClaim": map[string]any{
				"claimName": v.Name,
				"readOnly":  v.ReadOnly,
			},
		})
	}

	envList := make([]any, 0, len(req.Env))
	for _, e := range req.Env {
		envList = append(envList, map[string]any{
			"name":  e.Name,
			"value": e.Value,
		})
	}

	spec := map[string]any{
		"desiredState": "Running",
		"image":        req.Image,
		"rootDisk":     rootDiskSpec,
	}
	if req.DisplayName != "" {
		spec["displayName"] = req.DisplayName
	}
	if len(req.Command) > 0 {
		spec["command"] = stringSliceToAny(req.Command)
	}
	if len(req.Args) > 0 {
		spec["args"] = stringSliceToAny(req.Args)
	}
	if len(envList) > 0 {
		spec["env"] = envList
	}
	if len(volumesList) > 0 {
		spec["volumes"] = volumesList
	}
	if req.IdleShutdownMinutes > 0 || req.MaxRuntimeHours > 0 {
		lc := map[string]any{}
		if req.IdleShutdownMinutes > 0 {
			lc["idleShutdownMinutes"] = int64(req.IdleShutdownMinutes)
		}
		if req.MaxRuntimeHours > 0 {
			lc["maxRuntimeHours"] = int64(req.MaxRuntimeHours)
		}
		spec["lifecycle"] = lc
	}

	access := map[string]any{}
	if req.SSH != nil && req.SSH.Enabled {
		sshObj := map[string]any{
			"enabled": true,
		}
		if len(sshKeys) > 0 {
			sshObj["authorizedKeys"] = stringSliceToAny(sshKeys)
		}
		if req.SSH.Username != "" {
			sshObj["username"] = req.SSH.Username
		}
		access["ssh"] = sshObj
	}
	if len(req.Ports) > 0 {
		ports := make([]any, 0, len(req.Ports))
		for _, p := range req.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "HTTP"
			}
			ports = append(ports, map[string]any{
				"name":     p.Name,
				"port":     int64(p.Port),
				"protocol": proto,
			})
		}
		access["ports"] = ports
	}
	if len(access) > 0 {
		spec["access"] = access
	}

	meta := map[string]any{
		"name":      req.Name,
		"namespace": ns,
		"labels":    labels,
	}
	if len(annotations) > 0 {
		annAny := map[string]any{}
		for k, v := range annotations {
			annAny[k] = v
		}
		meta["annotations"] = annAny
	}

	coreObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBox",
			"metadata":   meta,
			"spec":       spec,
		},
	}

	itObj := CompileDevBoxResourcePatchObj(ns, req.Name, it, pool, req.Resources)
	return &DevBoxBundle{
		Core:         coreObj,
		InstanceType: itObj,
	}, nil
}

// CompileDevBoxResourcePatchObj creates the minimal SSA object owned by
// kp-apiserver-instancetype so a resize writes either a native flavor reference
// or explicit resources, and the two shapes cleanly prune each other.
//
// The devbox operator resolves spec.instanceTypeRef natively (D2=B): the
// flavor's cpu/memory/gpus/gpuModel/shmRatio win over spec.resources, and its
// nodeSelector/tolerations merge with the spec values. Only the ResourcePool
// contribution has no native CR reference, so it stays gateway-written.
func CompileDevBoxResourcePatchObj(ns, name string, it *ParsedInstanceType, pool *ParsedResourcePool, rawRes *domainv1.ResourceSpec) *unstructured.Unstructured {
	spec := map[string]any{}

	if it != nil {
		spec["instanceTypeRef"] = it.Name
	} else if rawRes != nil {
		resMap := map[string]any{"gpus": int64(rawRes.GPUs)}
		if rawRes.CPU != "" {
			resMap["cpu"] = rawRes.CPU
		}
		if rawRes.Memory != "" {
			resMap["memory"] = rawRes.Memory
		}
		if rawRes.GPUs > 0 && rawRes.GPUModel != "" {
			resMap["gpuModel"] = rawRes.GPUModel
		}
		if rawRes.ShmRatio != "" {
			resMap["shmRatio"] = rawRes.ShmRatio
		}
		spec["resources"] = resMap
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
			tolAny := make([]any, 0, len(tols))
			for _, t := range tols {
				tolAny = append(tolAny, t)
			}
			spec["tolerations"] = tolAny
		}
	}

	labels := map[string]any{}
	if it != nil && it.Name != "" {
		labels[wellknown.LabelInstanceType] = it.Name
	}
	if pool != nil && pool.Name != "" {
		labels[wellknown.LabelResourcePool] = pool.Name
	}

	meta := map[string]any{
		"name":      name,
		"namespace": ns,
	}
	if len(labels) > 0 {
		meta["labels"] = labels
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBox",
			"metadata":   meta,
			"spec":       spec,
		},
	}
}

// CompileDevBoxActionPatch translates stop/start/restart/reset-rootdisk into a
// DevBox merge patch honoring devbox controller semantics.
func CompileDevBoxActionPatch(action string, now time.Time) (map[string]any, error) {
	ts := now.UTC().Format(time.RFC3339)
	switch action {
	case "stop":
		return map[string]any{
			"spec": map[string]any{"desiredState": "Stopped"},
		}, nil
	case "start":
		return map[string]any{
			"spec": map[string]any{"desiredState": "Running"},
		}, nil
	case "restart":
		return map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{
					wellknown.AnnotationDevBoxAction: "restart=" + ts,
				},
			},
		}, nil
	case "reset-rootdisk":
		return map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{
					wellknown.AnnotationDevBoxAction: "reset-rootdisk=" + ts,
				},
			},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported devbox action %q", action)
	}
}

// CompileDevBoxCommit builds a DevBoxCommit CR (and optional ImagePrewarm CR).
func CompileDevBoxCommit(
	ns, boxName string,
	req *domainv1.DevBoxCommitRequest,
	defaults *domainv1.PlatformDefaults,
	actor string,
) (commitObj, prewarmObj *unstructured.Unstructured, err error) {
	if req == nil {
		return nil, nil, fmt.Errorf("commit request is required")
	}
	repo := strings.TrimSpace(req.Repository)
	if repo == "" {
		return nil, nil, fmt.Errorf("repository is required")
	}
	if !strings.Contains(repo, "/") && defaults != nil && defaults.Registry != "" {
		repo = strings.TrimRight(defaults.Registry, "/") + "/" + ns + "/" + repo
	}
	tags := append([]string(nil), req.Tags...)
	if len(tags) == 0 && strings.TrimSpace(req.Tag) != "" {
		tags = []string{strings.TrimSpace(req.Tag)}
	}
	if len(tags) == 0 {
		tags = []string{"latest"}
	}

	commitName := fmt.Sprintf("%s-%d", boxName, time.Now().UTC().Unix())
	spec := map[string]any{
		"devBoxName": boxName,
		"destination": map[string]any{
			"repository": repo,
			"tags":       stringSliceToAny(tags),
		},
		"prewarmNode":  req.Prewarm,
		"rebaseDevBox": req.Rebase,
	}
	if req.Compression != "" {
		spec["compression"] = req.Compression
	}
	if req.Consistency != "" {
		spec["consistency"] = req.Consistency
	}
	if req.Author != "" || req.Comment != "" {
		changes := map[string]any{}
		if req.Author != "" {
			changes["author"] = req.Author
		}
		if req.Comment != "" {
			changes["comment"] = req.Comment
		}
		spec["changes"] = changes
	}

	ann := map[string]any{}
	if actor != "" {
		ann[wellknown.AnnotationCreatedBy] = actor
	}

	commitObj = &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBoxCommit",
			"metadata": map[string]any{
				"name":        commitName,
				"namespace":   ns,
				"labels":      map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue, wellknown.LabelDevBoxName: boxName},
				"annotations": ann,
			},
			"spec": spec,
		},
	}

	if req.Prewarm {
		prewarmName := wellknown.SanitizeName("devbox-" + ns + "-" + commitName)
		prewarmObj = &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "devbox.scclabs.dev/v1alpha1",
				"kind":       "ImagePrewarm",
				"metadata": map[string]any{
					"name":   prewarmName,
					"labels": map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
				},
				"spec": map[string]any{
					"image": repo + ":" + tags[0],
				},
			},
		}
	}
	return commitObj, prewarmObj, nil
}

// ProjectDevBoxCommitView formats one DevBoxCommit CR into a DevBoxCommitView DTO.
func ProjectDevBoxCommitView(obj *unstructured.Unstructured) domainv1.DevBoxCommitView {
	if obj == nil {
		return domainv1.DevBoxCommitView{}
	}
	boxName, _, _ := unstructured.NestedString(obj.Object, "spec", "devBoxName")
	repo, _, _ := unstructured.NestedString(obj.Object, "spec", "destination", "repository")
	tags, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "destination", "tags")
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	digest, _, _ := unstructured.NestedString(obj.Object, "status", "digest")
	prewarm, _, _ := unstructured.NestedString(obj.Object, "status", "prewarmName")
	if prewarm == "" {
		prewarm, _, _ = unstructured.NestedString(obj.Object, "spec", "prewarmName")
	}
	return domainv1.DevBoxCommitView{
		CommitName:  obj.GetName(),
		DevBoxName:  boxName,
		Namespace:   obj.GetNamespace(),
		Repository:  repo,
		Tags:        tags,
		Phase:       phase,
		Digest:      digest,
		PrewarmName: prewarm,
	}
}

// DevBoxViewAccess carries the companion route objects and cluster-level
// gateway settings used to synthesize read-side access endpoints.
type DevBoxViewAccess struct {
	SSHRoute        *unstructured.Unstructured
	SSHGateway      *unstructured.Unstructured
	Domain          string
	Scheme          string
	PublicHTTPSPort int
}

// ProjectDevBoxView aggregates DevBox status, flavor metadata, volumes, and the
// companion SSHRoute command.
func ProjectDevBoxView(box, sshRoute, sshGateway *unstructured.Unstructured) domainv1.DevBoxView {
	return ProjectDevBoxViewWithAccess(box, DevBoxViewAccess{SSHRoute: sshRoute, SSHGateway: sshGateway})
}

// ProjectDevBoxViewWithAccess aggregates the DevBox read view and synthesizes
// external endpoints from the current gateway configuration.
//
// status.endpoints is the D3 contract: the DevBox operator publishes public
// access addresses on the CR so a platform can watch one resource. The gateway
// only fills keys the operator has not published yet, which keeps older
// operators working while the field rolls out; published values always win.
func ProjectDevBoxViewWithAccess(box *unstructured.Unstructured, access DevBoxViewAccess) domainv1.DevBoxView {
	if box == nil {
		return domainv1.DevBoxView{}
	}
	labels := box.GetLabels()
	ann := box.GetAnnotations()

	displayName, _, _ := unstructured.NestedString(box.Object, "spec", "displayName")
	image, _, _ := unstructured.NestedString(box.Object, "spec", "image")
	desiredState, _, _ := unstructured.NestedString(box.Object, "spec", "desiredState")
	phase, _, _ := unstructured.NestedString(box.Object, "status", "phase")
	startingStep, _, _ := unstructured.NestedString(box.Object, "status", "startingStep")
	message, _, _ := unstructured.NestedString(box.Object, "status", "message")
	nodeName, _, _ := unstructured.NestedString(box.Object, "status", "nodeName")
	podName, _, _ := unstructured.NestedString(box.Object, "status", "podName")
	rootDiskPVC, _, _ := unstructured.NestedString(box.Object, "status", "rootDiskPVC")
	rootDiskSize, _, _ := unstructured.NestedString(box.Object, "spec", "rootDisk", "size")
	rootDiskSC, _, _ := unstructured.NestedString(box.Object, "spec", "rootDisk", "storageClassName")
	rootDisk := &domainv1.DevBoxRootDiskView{
		PVCName:          rootDiskPVC,
		Size:             rootDiskSize,
		StorageClassName: rootDiskSC,
	}
	if retention, found, _ := unstructured.NestedInt64(box.Object, "spec", "rootDisk", "retentionDaysAfterStop"); found {
		days := int(retention)
		rootDisk.RetentionDaysAfterStop = &days
	}

	var resSpec *domainv1.ResourceSpec
	if rMap, ok, _ := unstructured.NestedMap(box.Object, "spec", "resources"); ok && len(rMap) > 0 {
		cpu := fmt.Sprint(rMap["cpu"])
		if cpu == "<nil>" {
			cpu = ""
		}
		mem := fmt.Sprint(rMap["memory"])
		if mem == "<nil>" {
			mem = ""
		}
		gpus, _, _ := unstructured.NestedInt64(rMap, "gpus")
		gpuModel, _, _ := unstructured.NestedString(rMap, "gpuModel")
		shm, _, _ := unstructured.NestedString(rMap, "shmRatio")
		resSpec = &domainv1.ResourceSpec{
			CPU:      cpu,
			Memory:   mem,
			GPUs:     int(gpus),
			GPUModel: gpuModel,
			ShmRatio: shm,
		}
	}

	var vols []domainv1.VolumeMountSpec
	if rawVols, ok, _ := unstructured.NestedSlice(box.Object, "spec", "volumes"); ok {
		for _, rv := range rawVols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			cn, _, _ := unstructured.NestedString(vm, "persistentVolumeClaim", "claimName")
			mp, _, _ := unstructured.NestedString(vm, "mountPath")
			ro, _, _ := unstructured.NestedBool(vm, "readOnly")
			if cn != "" {
				vols = append(vols, domainv1.VolumeMountSpec{
					Name:      cn,
					MountPath: mp,
					ReadOnly:  ro,
				})
			}
		}
	}

	endpoints := map[string]any{}
	sshEndpoint := DevBoxEndpointSSH(box, access.SSHRoute, access.SSHGateway)
	if sshEndpoint != "" {
		endpoints["ssh"] = sshEndpoint
	}
	if domain := strings.TrimSpace(access.Domain); domain != "" {
		httpScheme := firstNonEmptyString(access.Scheme, "https")
		grpcScheme := "grpcs"
		if strings.EqualFold(httpScheme, "http") {
			httpScheme = "http"
			grpcScheme = "grpc"
		} else {
			httpScheme = "https"
		}
		publicPorts := map[string]any{}
		for _, port := range devBoxExtraPorts(box) {
			scheme := httpScheme
			if strings.EqualFold(port.Protocol, "GRPC") {
				scheme = grpcScheme
			}
			host := DevBoxHTTPHost(box, port.Name, domain)
			publicPorts[port.Name] = DevBoxHTTPURL(host, access.PublicHTTPSPort, scheme)
		}
		if len(publicPorts) > 0 {
			endpoints["ports"] = publicPorts
		}
	}
	if published, ok, _ := unstructured.NestedMap(box.Object, "status", "endpoints"); ok && len(published) > 0 {
		mergeEndpointMap(endpoints, published)
	}
	if ssh, ok := endpoints["ssh"].(string); ok && strings.TrimSpace(ssh) != "" {
		sshEndpoint = strings.TrimSpace(ssh)
	}
	if len(endpoints) == 0 {
		endpoints = nil
	}

	sshCommand := ""
	if sshEndpoint != "" {
		sshCommand = SSHTargetCommand(sshEndpoint)
	}
	sshRouteName := ""
	if access.SSHRoute != nil {
		sshRouteName = access.SSHRoute.GetName()
	}

	var createdAt string
	if ts := box.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.DevBoxView{
		Name:           box.GetName(),
		Namespace:      box.GetNamespace(),
		DisplayName:    displayName,
		Image:          image,
		InstanceType:   labels[wellknown.LabelInstanceType],
		ResourcePool:   labels[wellknown.LabelResourcePool],
		PowerState:     desiredState,
		Phase:          phase,
		StartingStep:   startingStep,
		Message:        message,
		NodeName:       nodeName,
		PodName:        podName,
		RootDisk:       rootDisk,
		Resources:      resSpec,
		Volumes:        vols,
		SSHCommand:     sshCommand,
		SSHRouteName:   sshRouteName,
		Endpoints:      endpoints,
		Conditions:     extractConditionViews(box),
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(ann),
	}
}

func extractConditionViews(u *unstructured.Unstructured) []domainv1.ConditionView {
	raw, ok, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]domainv1.ConditionView, 0, len(raw))
	for _, rc := range raw {
		cm, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		t, _ := cm["type"].(string)
		s, _ := cm["status"].(string)
		r, _ := cm["reason"].(string)
		m, _ := cm["message"].(string)
		out = append(out, domainv1.ConditionView{
			Type:    t,
			Status:  s,
			Reason:  r,
			Message: m,
		})
	}
	return out
}

// mergeEndpointMap overlays published status.endpoints onto synthesized values.
// Nested maps (for example "ports") merge key by key so an operator can publish
// one port without dropping the gateway's remaining entries.
func mergeEndpointMap(dst, src map[string]any) {
	for k, v := range src {
		if sub, ok := v.(map[string]any); ok {
			if existing, ok := dst[k].(map[string]any); ok {
				mergeEndpointMap(existing, sub)
				continue
			}
		}
		dst[k] = v
	}
}

func stringSliceToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}
