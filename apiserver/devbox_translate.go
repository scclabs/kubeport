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

package apiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// translateDevBoxManifest compiles platform-level DevBox fields (resourcePool,
// instanceType, sharedVolume, publicData, systemDiskGiB, sshPublicKeys, ...)
// into the standalone devbox.scclabs.dev/v1alpha1 CRD schema before persistence.
// Pure standalone manifests without platform fields pass through with minimal
// workspace/SSH Secret wiring.
func (s *Server) translateDevBoxManifest(ctx context.Context, targetWS string, obj *unstructured.Unstructured) error {
	if obj == nil {
		return nil
	}
	spec, _ := obj.Object["spec"].(map[string]any)
	if spec == nil {
		return nil
	}

	if enableBuild, _ := spec["enableContainerBuild"].(bool); enableBuild {
		return api.BadRequest(
			"spec.enableContainerBuild is not supported; use image commit to snapshot the DevBox root disk",
			"remove spec.enableContainerBuild and use `kpctl image commit <devbox> --target <image>` instead",
		)
	}
	delete(spec, "enableContainerBuild")

	wsName := strings.TrimSpace(strField(spec, "workspace"))
	if wsName == "" {
		wsName = strings.TrimSpace(targetWS)
	}
	poolName := strings.TrimSpace(strField(spec, "resourcePool"))
	itName := strings.TrimSpace(strField(spec, "instanceType"))
	queueName := strings.TrimSpace(strField(spec, "queue"))
	explicitPriority := strings.TrimSpace(strField(spec, "priority"))
	storageClassName := strings.TrimSpace(strField(spec, "storageClassName"))
	systemDiskGiB, hasDiskGiB := int64Field(spec, "systemDiskGiB")
	startSuspended, hasStartSuspended := spec["startSuspended"].(bool)
	sshEnabledVal, hasSSHEnabled := spec["sshEnabled"].(bool)
	sshPubKeys := stringSliceField(spec["sshPublicKeys"])

	for _, key := range []string{
		"workspace", "owner", "resourcePool", "instanceType",
		"queue", "priority", "startSuspended", "systemDiskGiB",
		"storageClassName", "sshPublicKeys", "sshEnabled", "cpuSet",
	} {
		delete(spec, key)
	}

	if hasStartSuspended && startSuspended {
		if _, hasSuspend := spec["suspend"]; !hasSuspend {
			spec["suspend"] = true
		}
	}

	if hasDiskGiB || storageClassName != "" {
		rd := ensureSubMap(spec, "rootDisk")
		if hasDiskGiB && systemDiskGiB > 0 {
			if _, exists := rd["sizeGiB"]; !exists {
				rd["sizeGiB"] = systemDiskGiB
			}
		}
		if storageClassName != "" {
			if _, exists := rd["storageClassName"]; !exists {
				rd["storageClassName"] = storageClassName
			}
		}
	}

	if hasSSHEnabled || len(sshPubKeys) > 0 {
		sshMap := ensureSubMap(spec, "ssh")
		if hasSSHEnabled {
			if _, exists := sshMap["enabled"]; !exists {
				sshMap["enabled"] = sshEnabledVal
			}
		}
		if len(sshPubKeys) > 0 {
			existing := stringSliceField(sshMap["authorizedKeys"])
			for _, k := range sshPubKeys {
				k = strings.TrimSpace(k)
				if k != "" && !slices.Contains(existing, k) {
					existing = append(existing, k)
				}
			}
			sshMap["authorizedKeys"] = toAnySlice(existing)
		}
	}

	var dyn dynamic.Interface
	needDyn := func() (dynamic.Interface, error) {
		if dyn != nil {
			return dyn, nil
		}
		sc, err := s.scope(ctx, s.cfg.ClusterName)
		if err != nil {
			return nil, FromAPI(err)
		}
		dyn = sc.dyn
		return dyn, nil
	}

	var (
		effPool *workspacev1alpha1.ResourcePoolSpec
		itSpec  *workspacev1alpha1.InstanceTypeSpec
	)
	if queueName == "" && poolName == "" && wsName != "" {
		if d, dErr := needDyn(); dErr == nil {
			var qObj workspacev1alpha1.Queue
			if gErr := fetchTyped(ctx, d, "Queue", wellknown.WorkspaceNamespace(wsName), wellknown.QueueOnDemand, &qObj); gErr == nil {
				queueName = wellknown.QueueOnDemand
			}
		}
	}
	if err := kubeutil.ValidateQueueAdmission(wellknown.WorkloadDevBox, queueName, false); err != nil {
		return api.BadRequest(err.Error(), fmt.Sprintf("use queue %q for DevBox workloads", wellknown.QueueOnDemand))
	}

	if poolName != "" || itName != "" {
		d, err := needDyn()
		if err != nil {
			return err
		}
		if poolName != "" {
			var pool workspacev1alpha1.ResourcePool
			if err := fetchTyped(ctx, d, "ResourcePool", "", poolName, &pool); err != nil {
				if apierrors.IsNotFound(err) {
					return api.BadRequest(fmt.Sprintf("resourcePool %q does not exist", poolName), "run `kpctl workspace pools`")
				}
				return FromAPI(err)
			}
			wsObj := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: wsName}}
			if wsName != "" {
				var fetchedWS workspacev1alpha1.Workspace
				if gErr := fetchTyped(ctx, d, "Workspace", "", wsName, &fetchedWS); gErr == nil {
					wsObj = &fetchedWS
				} else if !apierrors.IsNotFound(gErr) {
					return FromAPI(gErr)
				}
			}
			if err := kubeutil.ValidatePoolAccess(wsObj, &pool, wellknown.WorkloadDevBox); err != nil {
				return api.Forbidden(err.Error(), "")
			}
			effPool = kubeutil.EffectivePoolSpec(&pool)
		}
		if itName != "" {
			var it workspacev1alpha1.InstanceType
			if err := fetchTyped(ctx, d, "InstanceType", "", itName, &it); err != nil {
				if apierrors.IsNotFound(err) {
					return api.BadRequest(fmt.Sprintf("instanceType %q does not exist", itName), "run `kpctl workspace instancetypes`")
				}
				return FromAPI(err)
			}
			itSpec = &it.Spec
			applyInstanceTypeResources(spec, itSpec)
			if it.Spec.SystemDiskGiB > 0 {
				rd, _ := spec["rootDisk"].(map[string]any)
				if rd == nil || rd["sizeGiB"] == nil {
					ensureSubMap(spec, "rootDisk")["sizeGiB"] = int64(it.Spec.SystemDiskGiB)
				}
			}
		}

		sched := ensureSubMap(spec, "scheduling")
		nsSel, tols := kubeutil.PlacementForQueue(effPool, itSpec, queueName)
		mergeStringMapField(sched, "nodeSelector", nsSel)
		appendTolerationsField(sched, tols)

		priorityClass := explicitPriority
		if priorityClass == "" {
			if effPool != nil && effPool.BillingMode == wellknown.BillingSpot {
				priorityClass = wellknown.PrioritySpotOpportunistic
			} else {
				priorityClass = wellknown.PriorityDevBox
			}
		}
		if strField(sched, "priorityClassName") == "" && priorityClass != "" {
			sched["priorityClassName"] = priorityClass
		}
	} else if explicitPriority != "" {
		sched := ensureSubMap(spec, "scheduling")
		if strField(sched, "priorityClassName") == "" {
			sched["priorityClassName"] = explicitPriority
		}
	}

	if rawVols, ok := spec["volumes"].([]any); ok && len(rawVols) > 0 {
		translatedVols, err := translateDevBoxVolumes(ctx, needDyn, wsName, rawVols)
		if err != nil {
			return err
		}
		spec["volumes"] = translatedVols
	}

	// Wire workspace defaults (authorized keys secret + pull secret) only when SSH is enabled.
	if wsName != "" {
		sshEnabled := true
		if sshMap, _ := spec["ssh"].(map[string]any); sshMap != nil {
			if e, ok := sshMap["enabled"].(bool); ok {
				sshEnabled = e
			}
		}
		if sshEnabled {
			sshMap := ensureSubMap(spec, "ssh")
			if strField(sshMap, "authorizedKeysSecretRef") == "" {
				sshMap["authorizedKeysSecretRef"] = wellknown.DevBoxAuthorizedKeysSecret
			}
		}
		if poolName != "" || itName != "" {
			sched := ensureSubMap(spec, "scheduling")
			pullSecrets := stringSliceField(sched["imagePullSecrets"])
			wsPull := wellknown.ImagePullSecretRef(wsName)
			if !slices.Contains(pullSecrets, wsPull) {
				pullSecrets = append(pullSecrets, wsPull)
				sched["imagePullSecrets"] = toAnySlice(pullSecrets)
			}
		}
	}

	if queueName != "" {
		sched := ensureSubMap(spec, "scheduling")
		if strField(sched, "queueName") == "" {
			sched["queueName"] = queueName
		}
	}

	platformLabels := map[string]string{}
	if wsName != "" {
		platformLabels[wellknown.LabelWorkspace] = wsName
	}
	if poolName != "" {
		platformLabels[wellknown.LabelResourcePool] = poolName
	}
	if itName != "" {
		platformLabels[wellknown.LabelInstanceType] = itName
	}
	if effPool != nil && effPool.BillingMode != "" {
		platformLabels[wellknown.LabelBillingMode] = effPool.BillingMode
	}
	if queueName != "" {
		platformLabels[wellknown.LabelQueue] = queueName
		platformLabels[wellknown.LabelKueueQueueName] = queueName
		if queueName == wellknown.QueueOnDemand {
			platformLabels[wellknown.LabelQueueClass] = wellknown.QueueClassOnDemand
			if platformLabels[wellknown.LabelBillingMode] == "" {
				platformLabels[wellknown.LabelBillingMode] = wellknown.BillingElastic
			}
		}
	}
	if len(platformLabels) > 0 {
		applyDevBoxLabels(obj, spec, platformLabels)
	}
	return nil
}

func translateDevBoxVolumes(
	ctx context.Context,
	needDyn func() (dynamic.Interface, error),
	wsName string,
	rawVols []any,
) ([]any, error) {
	out := make([]any, 0, len(rawVols))
	for i, item := range rawVols {
		vm, ok := item.(map[string]any)
		if !ok {
			return nil, api.BadRequest(fmt.Sprintf("volumes[%d] must be an object", i), "")
		}
		kindStr := strings.ToLower(strings.TrimSpace(strField(vm, "kind")))
		switch kindStr {
		case "":
			claim := strings.TrimSpace(strField(vm, "claimName"))
			if claim == "" {
				return nil, api.BadRequest(fmt.Sprintf("volumes[%d].claimName is required", i), "")
			}
			out = append(out, buildPVCVolumeMap(claim, strField(vm, "mountPath"), strField(vm, "subPath"), boolField(vm, "readOnly")))
		case "objectmount", "clouddisk":
			return nil, api.BadRequest(
				fmt.Sprintf("volume kind %q is not supported on DevBox; use kind \"pvc\" or \"sharedVolume\"", kindStr),
				"replace with a standard PVC (kind: pvc) or SharedVolume",
			)
		case "pvc":
			claim := strings.TrimSpace(strField(vm, "claimName"))
			if claim == "" {
				claim = strings.TrimSpace(strField(vm, "name"))
			}
			if claim == "" {
				return nil, api.BadRequest(fmt.Sprintf("volumes[%d].claimName is required for kind %q", i, kindStr), "")
			}
			out = append(out, buildPVCVolumeMap(claim, strField(vm, "mountPath"), strField(vm, "subPath"), boolField(vm, "readOnly")))
		case "sharedvolume":
			name := strings.TrimSpace(strField(vm, "name"))
			if name == "" {
				return nil, api.BadRequest(fmt.Sprintf("volumes[%d].name is required for sharedVolume", i), "")
			}
			d, err := needDyn()
			if err != nil {
				return nil, err
			}
			k, err := kinds.LookupKind("SharedVolume")
			if err != nil {
				return nil, FromAPI(err)
			}
			svUnst, err := d.Resource(kinds.GVR(&k)).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				if apierrors.IsNotFound(err) {
					return nil, api.BadRequest(fmt.Sprintf("sharedVolume %q does not exist", name), "run `kpctl storage list`")
				}
				return nil, FromAPI(err)
			}
			if !workspaceAllowedForSharedVolume(svUnst, wsName) {
				return nil, api.Forbidden("shared volume "+name+" is restricted to other workspaces", "")
			}
			var sv storagev1alpha1.SharedVolume
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(svUnst.Object, &sv); err != nil {
				return nil, FromAPI(err)
			}
			effMount, effSub, effRO := kubeutil.EffectiveSharedVolumeMount(
				&sv, wsName, name, strField(vm, "mountPath"), strField(vm, "subPath"), boolField(vm, "readOnly"),
			)
			claim := "kp-sharedvolume-" + wellknown.SanitizeName(name)
			out = append(out, buildPVCVolumeMap(claim, effMount, effSub, effRO))
		case "publicdata":
			name := strings.TrimSpace(strField(vm, "name"))
			if name == "" {
				return nil, api.BadRequest(fmt.Sprintf("volumes[%d].name is required for publicData", i), "")
			}
			d, err := needDyn()
			if err != nil {
				return nil, err
			}
			var pd storagev1alpha1.PublicData
			if err := fetchTyped(ctx, d, "PublicData", "", name, &pd); err != nil {
				if apierrors.IsNotFound(err) {
					return nil, api.BadRequest(fmt.Sprintf("publicData %q does not exist", name), "")
				}
				return nil, FromAPI(err)
			}
			mp := strings.TrimSpace(strField(vm, "mountPath"))
			if mp == "" {
				mp = strings.TrimSpace(pd.Spec.MountPath)
			}
			if mp == "" {
				mp = "/mnt/" + wellknown.SanitizeName(name)
			}
			claim := "kp-publicdata-" + wellknown.SanitizeName(name)
			out = append(out, buildPVCVolumeMap(claim, mp, strField(vm, "subPath"), true))
		default:
			return nil, api.BadRequest(fmt.Sprintf("unsupported volume kind %q on DevBox", kindStr), "supported: pvc, sharedVolume, publicData")
		}
	}
	return out, nil
}

func buildPVCVolumeMap(claimName, mountPath, subPath string, readOnly bool) map[string]any {
	m := map[string]any{
		"claimName": claimName,
	}
	if strings.TrimSpace(mountPath) != "" {
		m["mountPath"] = strings.TrimSpace(mountPath)
	}
	if strings.TrimSpace(subPath) != "" {
		m["subPath"] = strings.TrimSpace(subPath)
	}
	if readOnly {
		m["readOnly"] = true
	}
	return m
}

func (s *Server) resizeDevBox(w http.ResponseWriter, r *http.Request, c *call, target dynamic.ResourceInterface, name, targetWS string) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		writeErr(w, api.BadRequest("invalid resize body: "+err.Error(), ""))
		return
	}

	instanceType := strings.TrimSpace(strField(body, "instanceType"))
	poolName := strings.TrimSpace(strField(body, "resourcePool"))
	_, hasResources := body["resources"]
	_, hasScheduling := body["scheduling"]

	specPatch := map[string]any{}
	var metaLabels map[string]string

	if instanceType == "" && !hasResources && !hasScheduling {
		writeErr(w, api.BadRequest("resize needs instanceType or resources", `{"instanceType":"a100-1"}`))
		return
	}

	if hasResources {
		specPatch["resources"] = body["resources"]
	}
	if hasScheduling {
		specPatch["scheduling"] = body["scheduling"]
	}

	if instanceType != "" {
		cur, gErr := target.Get(r.Context(), name, metav1.GetOptions{})
		if gErr != nil {
			writeErr(w, FromAPI(gErr))
			return
		}
		if poolName == "" {
			poolName = strings.TrimSpace(cur.GetLabels()[wellknown.LabelResourcePool])
		}
		wsName := strings.TrimSpace(targetWS)
		if wsName == "" {
			wsName = strings.TrimSpace(cur.GetLabels()[wellknown.LabelWorkspace])
		}
		if wsName == "" {
			wsName = cur.GetNamespace()
		}

		sc, dErr := s.scope(r.Context(), s.cfg.ClusterName)
		if dErr != nil {
			writeErr(w, FromAPI(dErr))
			return
		}
		d := sc.dyn
		var effPool *workspacev1alpha1.ResourcePoolSpec
		if poolName != "" {
			var pool workspacev1alpha1.ResourcePool
			if err := fetchTyped(r.Context(), d, "ResourcePool", "", poolName, &pool); err != nil {
				if apierrors.IsNotFound(err) {
					writeErr(w, api.BadRequest(fmt.Sprintf("resourcePool %q does not exist", poolName), ""))
					return
				}
				writeErr(w, FromAPI(err))
				return
			}
			wsObj := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: wsName}}
			if wsName != "" {
				var fetchedWS workspacev1alpha1.Workspace
				if err := fetchTyped(r.Context(), d, "Workspace", "", wsName, &fetchedWS); err == nil {
					wsObj = &fetchedWS
				} else if !apierrors.IsNotFound(err) {
					writeErr(w, FromAPI(err))
					return
				}
			}
			if err := kubeutil.ValidatePoolAccess(wsObj, &pool, wellknown.WorkloadDevBox); err != nil {
				writeErr(w, api.Forbidden(err.Error(), ""))
				return
			}
			effPool = kubeutil.EffectivePoolSpec(&pool)
		}

		var it workspacev1alpha1.InstanceType
		if err := fetchTyped(r.Context(), d, "InstanceType", "", instanceType, &it); err != nil {
			if apierrors.IsNotFound(err) {
				writeErr(w, api.BadRequest(fmt.Sprintf("instanceType %q does not exist", instanceType), ""))
				return
			}
			writeErr(w, FromAPI(err))
			return
		}

		applyInstanceTypeResources(specPatch, &it.Spec)
		nsSel, tols := kubeutil.PlacementFor(effPool, &it.Spec)
		sched := ensureSubMap(specPatch, "scheduling")
		sched["nodeSelector"] = toStringAnyMap(nsSel)
		sched["tolerations"] = tolerationsToAny(tols)
		if effPool != nil && effPool.BillingMode == wellknown.BillingSpot {
			sched["priorityClassName"] = wellknown.PrioritySpotOpportunistic
		} else if strField(sched, "priorityClassName") == "" {
			sched["priorityClassName"] = wellknown.PriorityDevBox
		}

		metaLabels = map[string]string{
			wellknown.LabelInstanceType: instanceType,
		}
		if poolName != "" {
			metaLabels[wellknown.LabelResourcePool] = poolName
		}
		if effPool != nil && effPool.BillingMode != "" {
			metaLabels[wellknown.LabelBillingMode] = effPool.BillingMode
		}
		specPatch["podLabels"] = toStringAnyMap(metaLabels)
	}
	_ = c

	patchObj := map[string]any{"spec": specPatch}
	if len(metaLabels) > 0 {
		patchObj["metadata"] = map[string]any{"labels": toStringAnyMap(metaLabels)}
	}
	patchBytes, err := json.Marshal(patchObj)
	if err != nil {
		writeErr(w, api.BadRequest("encode resize patch: "+err.Error(), ""))
		return
	}
	patched, err := target.Patch(r.Context(), name, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, patched)
}

func fetchTyped[T any](ctx context.Context, d dynamic.Interface, kindName, ns, name string, dst *T) error {
	k, err := kinds.LookupKind(kindName)
	if err != nil {
		return err
	}
	res := d.Resource(kinds.GVR(&k))
	var u *unstructured.Unstructured
	if ns != "" {
		u, err = res.Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	} else {
		u, err = res.Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return err
	}
	return runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, dst)
}

func applyInstanceTypeResources(spec map[string]any, it *workspacev1alpha1.InstanceTypeSpec) {
	if it == nil {
		return
	}
	res := ensureSubMap(spec, "resources")
	if it.CPU > 0 {
		res["cpu"] = strconv.FormatInt(int64(it.CPU), 10)
	}
	if strings.TrimSpace(it.Memory) != "" {
		res["memory"] = it.Memory
	}
	if it.GPU != nil && *it.GPU > 0 {
		res["gpu"] = int64(*it.GPU)
		res["gpuResourceName"] = kubeutil.GPUResourceName(it.GPUType)
	} else {
		delete(res, "gpu")
		delete(res, "gpuResourceName")
	}
	if strings.TrimSpace(it.EphemeralStorage) != "" {
		res["ephemeralStorage"] = it.EphemeralStorage
	}
	if it.RDMA {
		extra := ensureSubMap(res, "extra")
		extra[kubeutil.ResourceRDMA] = "1"
	}
}

func applyDevBoxLabels(obj *unstructured.Unstructured, spec map[string]any, kv map[string]string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	podLabels := ensureSubMap(spec, "podLabels")
	for k, v := range kv {
		labels[k] = v
		podLabels[k] = v
	}
	obj.SetLabels(labels)
}

func ensureSubMap(parent map[string]any, key string) map[string]any {
	if m, ok := parent[key].(map[string]any); ok && m != nil {
		return m
	}
	m := map[string]any{}
	parent[key] = m
	return m
}

func mergeStringMapField(parent map[string]any, key string, add map[string]string) {
	if len(add) == 0 {
		return
	}
	m := ensureSubMap(parent, key)
	for k, v := range add {
		m[k] = v
	}
}

func appendTolerationsField(parent map[string]any, tols []corev1.Toleration) {
	if len(tols) == 0 {
		return
	}
	existing, _ := parent["tolerations"].([]any)
	added := tolerationsToAny(tols)
	parent["tolerations"] = append(existing, added...)
}

func tolerationsToAny(tols []corev1.Toleration) []any {
	out := make([]any, 0, len(tols))
	for _, t := range tols {
		m := map[string]any{}
		if t.Key != "" {
			m["key"] = t.Key
		}
		if t.Operator != "" {
			m["operator"] = string(t.Operator)
		}
		if t.Value != "" {
			m["value"] = t.Value
		}
		if t.Effect != "" {
			m["effect"] = string(t.Effect)
		}
		out = append(out, m)
	}
	return out
}

func toStringAnyMap(in map[string]string) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func strField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func boolField(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func int64Field(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

func stringSliceField(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return slices.Clone(v)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
