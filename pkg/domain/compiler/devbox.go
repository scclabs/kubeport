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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// DevBoxBundle holds the split-fieldManager objects compiled for a DevBox.
type DevBoxBundle struct {
	Core         *unstructured.Unstructured
	InstanceType *unstructured.Unstructured
}

// ResolvedModelMount represents a verified ModelCache mount specification.
type ResolvedModelMount struct {
	ModelCache string
	MountPath  string
	ClaimName  string
	SubPath    string
	Mode       string
	HostPath   string
}

// CompileDevBox compiles a DevBoxCreateRequest into split SSA objects
// (Core + InstanceType).
func CompileDevBox(
	ns string,
	req *domainv1.DevBoxCreateRequest,
	it *ParsedInstanceType,
	pool *ParsedResourcePool,
	modelMounts []ResolvedModelMount,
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

	rootDiskSize := strings.TrimSpace(req.RootDiskSize)
	if rootDiskSize == "" {
		if it != nil && it.SystemDiskGiB > 0 {
			rootDiskSize = fmt.Sprintf("%dGi", it.SystemDiskGiB)
		} else {
			rootDiskSize = "50Gi"
		}
	}
	rootDiskSC := strings.TrimSpace(req.RootDiskStorageClass)
	if rootDiskSC == "" && defaults != nil {
		rootDiskSC = defaults.StorageClass
	}
	if rootDiskSC == "" {
		return nil, fmt.Errorf("rootDiskStorageClass is required when no default cluster StorageClass exists")
	}

	persist := true
	if req.PersistWorkspace != nil {
		persist = *req.PersistWorkspace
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

	// Build volumes (DevBox.spec.volumes[] does not carry subPath, so modelCache
	// subPaths are projected via env vars and tracked in response views).
	volumesList := make([]any, 0, len(req.Volumes)+len(modelMounts))
	seenVolNames := map[string]bool{}
	for _, v := range req.Volumes {
		volName := wellknown.SanitizeName(v.Name)
		if volName == "" {
			volName = wellknown.SanitizeName(v.MountPath)
		}
		seenVolNames[volName] = true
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

	envList := make([]any, 0, len(req.Env)+len(modelMounts))
	for _, e := range req.Env {
		envList = append(envList, map[string]any{
			"name":  e.Name,
			"value": e.Value,
		})
	}
	for _, m := range modelMounts {
		if m.ClaimName == "" {
			continue
		}
		volName := "model-" + wellknown.SanitizeName(m.ModelCache)
		if !seenVolNames[volName] {
			seenVolNames[volName] = true
			volumesList = append(volumesList, map[string]any{
				"name":      volName,
				"mountPath": m.MountPath,
				"readOnly":  true,
				"persistentVolumeClaim": map[string]any{
					"claimName": m.ClaimName,
					"readOnly":  true,
				},
			})
		}
		if m.SubPath != "" {
			envKey := "MODEL_" + strings.ToUpper(strings.ReplaceAll(wellknown.SanitizeName(m.ModelCache), "-", "_")) + "_SUBPATH"
			envList = append(envList, map[string]any{
				"name":  envKey,
				"value": m.SubPath,
			})
		}
	}

	spec := map[string]any{
		"desiredState": "Running",
		"image":        req.Image,
		"preemptible":  req.Preemptible,
		"rootDisk": map[string]any{
			"size":             rootDiskSize,
			"storageClassName": rootDiskSC,
			"persistWorkspace": persist,
		},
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
// kp-apiserver-instancetype so resizing cleanly prunes obsolete GPU/scheduler fields.
func CompileDevBoxResourcePatchObj(ns, name string, it *ParsedInstanceType, pool *ParsedResourcePool, rawRes *domainv1.ResourceSpec) *unstructured.Unstructured {
	resMap := map[string]any{}
	var nodeSelector map[string]string
	var tolerations []map[string]any

	if it != nil {
		resMap["cpu"] = fmt.Sprintf("%d", it.CPU)
		resMap["memory"] = it.Memory
		resMap["gpus"] = it.GPUs
		if it.GPUs > 0 && it.GPUModel != "" {
			resMap["gpuModel"] = it.GPUModel
		}
		if it.SharedMemory != "" {
			// DevBox uses shmRatio; leave default if unspecified unless sharedMemory is numeric ratio.
			resMap["shmRatio"] = "0.5"
		}
		nodeSelector, tolerations = MergeInstanceTypeScheduling(it, pool)
	} else if rawRes != nil {
		if rawRes.CPU != "" {
			resMap["cpu"] = rawRes.CPU
		}
		if rawRes.Memory != "" {
			resMap["memory"] = rawRes.Memory
		}
		resMap["gpus"] = int64(rawRes.GPUs)
		if rawRes.GPUs > 0 && rawRes.GPUModel != "" {
			resMap["gpuModel"] = rawRes.GPUModel
		}
		if rawRes.ShmRatio != "" {
			resMap["shmRatio"] = rawRes.ShmRatio
		}
	}

	spec := map[string]any{
		"resources": resMap,
	}
	if len(nodeSelector) > 0 {
		nsAny := map[string]any{}
		for k, v := range nodeSelector {
			nsAny[k] = v
		}
		spec["nodeSelector"] = nsAny
	}
	if len(tolerations) > 0 {
		tolAny := make([]any, 0, len(tolerations))
		for _, t := range tolerations {
			tolAny = append(tolAny, t)
		}
		spec["tolerations"] = tolAny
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

// DevBoxSSHRouteName returns the gateway-projected companion SSHRoute name,
// distinct from <devbox-name> which the devbox controller owns when gatewayRef is set.
func DevBoxSSHRouteName(devboxName string) string {
	return devboxName + "-ssh"
}

// CompileDevBoxSSHRoute builds a companion sshgw.scclabs.dev/v1alpha1 SSHRoute
// pointing to the DevBox backend Service.
func CompileDevBoxSSHRoute(
	box *unstructured.Unstructured,
	gatewayName, gatewayNS string,
	sourceCIDRs []string,
) *unstructured.Unstructured {
	if box == nil {
		return nil
	}
	sshEnabled, _, _ := unstructured.NestedBool(box.Object, "spec", "access", "ssh", "enabled")
	keys, _, _ := unstructured.NestedStringSlice(box.Object, "spec", "access", "ssh", "authorizedKeys")
	if !sshEnabled || len(keys) == 0 {
		return nil
	}

	if gatewayName == "" {
		gatewayName = "default"
	}
	if gatewayNS == "" {
		gatewayNS = wellknown.DefaultSystemNS
	}
	username, _, _ := unstructured.NestedString(box.Object, "spec", "access", "ssh", "username")
	if username == "" {
		username = wellknown.SanitizeName(box.GetNamespace() + "-" + box.GetName())
		if len(username) > 32 {
			username = username[:32]
		}
	}

	rule := map[string]any{
		"matches":        []any{map[string]any{"username": username}},
		"authorizedKeys": stringSliceToAny(keys),
		"backendRefs": []any{
			map[string]any{
				"name":     box.GetName(),
				"port":     int64(22),
				"username": "root",
			},
		},
	}
	if len(sourceCIDRs) > 0 {
		rule["allowedCIDRs"] = stringSliceToAny(sourceCIDRs)
	}

	route := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "sshgw.scclabs.dev/v1alpha1",
			"kind":       "SSHRoute",
			"metadata": map[string]any{
				"name":      DevBoxSSHRouteName(box.GetName()),
				"namespace": box.GetNamespace(),
				"labels": map[string]any{
					wellknown.LabelManagedBy:  wellknown.ManagedByValue,
					wellknown.LabelParentKind: "DevBox",
					wellknown.LabelParentName: box.GetName(),
				},
				"annotations": map[string]any{
					wellknown.AnnotationParentGen: fmt.Sprintf("%d", box.GetGeneration()),
				},
			},
			"spec": map[string]any{
				"parentRefs": []any{
					map[string]any{
						"name":      gatewayName,
						"namespace": gatewayNS,
					},
				},
				"rules": []any{rule},
			},
		},
	}
	if box.GetUID() != "" {
		f := false
		route.SetOwnerReferences([]metav1.OwnerReference{{
			APIVersion:         "devbox.scclabs.dev/v1alpha1",
			Kind:               "DevBox",
			Name:               box.GetName(),
			UID:                box.GetUID(),
			Controller:         &f,
			BlockOwnerDeletion: &f,
		}})
	}
	return route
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

// ProjectDevBoxView aggregates DevBox status, flavor metadata, volumes, and SSHRoute command.
func ProjectDevBoxView(box, sshRoute, sshGateway *unstructured.Unstructured) domainv1.DevBoxView {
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
	endpoints, _, _ := unstructured.NestedMap(box.Object, "status", "endpoints")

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

	sshCommand, _, _ := unstructured.NestedString(endpoints, "ssh")
	sshRouteName := ""
	if sshRoute != nil {
		sshRouteName = sshRoute.GetName()
		if sshCommand == "" {
			sshCommand = buildSSHCommand(sshRoute, sshGateway)
		}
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
		RootDiskPVC:    rootDiskPVC,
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

func buildSSHCommand(sshRoute, sshGateway *unstructured.Unstructured) string {
	rules, ok, _ := unstructured.NestedSlice(sshRoute.Object, "spec", "rules")
	if !ok || len(rules) == 0 {
		return ""
	}
	r0, ok := rules[0].(map[string]any)
	if !ok {
		return ""
	}
	matches, _, _ := unstructured.NestedSlice(r0, "matches")
	if len(matches) == 0 {
		return ""
	}
	m0, _ := matches[0].(map[string]any)
	user, _ := m0["username"].(string)
	if user == "" || sshGateway == nil {
		return ""
	}
	addrs, _, _ := unstructured.NestedStringSlice(sshGateway.Object, "status", "addresses")
	if len(addrs) == 0 {
		return ""
	}
	port := int64(22)
	if listeners, ok, _ := unstructured.NestedSlice(sshGateway.Object, "spec", "listeners"); ok && len(listeners) > 0 {
		if l0, ok := listeners[0].(map[string]any); ok {
			if p, ok, _ := unstructured.NestedInt64(l0, "port"); ok && p > 0 {
				port = p
			}
		}
	}
	if port == 22 {
		return fmt.Sprintf("ssh %s@%s", user, addrs[0])
	}
	return fmt.Sprintf("ssh %s@%s -p %d", user, addrs[0], port)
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

func stringSliceToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}
