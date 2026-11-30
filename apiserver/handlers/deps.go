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

// Package handlers implements the product-domain REST endpoints for KubePort's
// capability-aware composition gateway.
package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/reconciler"
	"github.com/scclabs/kubeport/apiserver/ssa"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// Deps provides gateway infrastructure required by domain handlers.
type Deps struct {
	ClusterName            string
	CLIBinary              string
	Cache                  *cache.Store
	STS                    *sts.Issuer
	Reconciler             *reconciler.Reconciler
	Log                    *slog.Logger
	Authenticate           func(r *http.Request) (*identity.Principal, error)
	RequireNamespaceExists func(ctx context.Context, cluster, ns string) error
	SyncDiscovery          func(ctx context.Context, force bool)
	DynamicFor             func(ctx context.Context, p *identity.Principal, cluster, ns string) (dynamic.Interface, error)
	ClientsetFor           func(ctx context.Context, p *identity.Principal, cluster, ns string) (kubernetes.Interface, error)
	StreamLogs             func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string)
	ExecWorkload           func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string)
	MapError               func(err error) *api.Error
}

// Handler bundles shared helpers across all domain handler groups.
type Handler struct {
	deps Deps
}

// New constructs a domain Handler.
func New(deps *Deps) *Handler {
	if deps == nil {
		return &Handler{}
	}
	return &Handler{deps: *deps}
}

func (h *Handler) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := h.deps.Authenticate(r)
	if err != nil {
		cli := h.deps.CLIBinary
		if cli == "" {
			cli = "kpctl"
		}
		h.writeErr(w, api.Unauthenticated(err.Error(), "run `"+cli+" auth login`"))
		return nil, false
	}
	if cluster := firstNonEmpty(r.Header.Get(api.HeaderCluster), r.URL.Query().Get("cluster")); cluster != "" && h.deps.ClusterName != "" && cluster != h.deps.ClusterName {
		h.writeErr(w, api.NotFound("cluster "+cluster+" not found", "omit ?cluster or target "+h.deps.ClusterName))
		return nil, false
	}
	return p, true
}

func (h *Handler) requireNamespace(w http.ResponseWriter, r *http.Request, p *identity.Principal) (string, bool) {
	ns := api.ResolveRequestedNamespace(r)
	if ns == "" {
		h.writeErr(w, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/..."))
		return "", false
	}
	if !p.AllowsNamespace(ns) {
		h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
		return "", false
	}
	if h.deps.RequireNamespaceExists != nil {
		if err := h.deps.RequireNamespaceExists(r.Context(), h.deps.ClusterName, ns); err != nil {
			h.writeErr(w, err)
			return "", false
		}
	}
	return ns, true
}

func (h *Handler) requireFeature(w http.ResponseWriter, r *http.Request, feature string) bool {
	if h.deps.SyncDiscovery != nil {
		h.deps.SyncDiscovery(r.Context(), false)
	}
	if !h.deps.Cache.FeatureEnabled(r.Context(), feature) {
		h.writeErr(w, &api.Error{
			Status:  http.StatusNotImplemented,
			Code:    api.CodeCapabilityDisabled,
			Message: "capability " + feature + " is not enabled on this cluster",
			Hint:    "enable the corresponding operator subchart or check GET /v1/capabilities",
		})
		return false
	}
	return true
}

func (h *Handler) ssaFor(ctx context.Context, p *identity.Principal, ns string) (*ssa.Executor, error) {
	dyn, err := h.deps.DynamicFor(ctx, p, h.deps.ClusterName, ns)
	if err != nil {
		return nil, err
	}
	return ssa.NewExecutor(dyn), nil
}

func (h *Handler) systemSSA() *ssa.Executor {
	return ssa.NewExecutor(h.deps.Cache.Dynamic())
}

func (h *Handler) readJSONBody(r *http.Request, dst any) (idemKey, reqHash string, err error) {
	body, err := api.ReadBody(r)
	if err != nil {
		return "", "", err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return "", "", api.BadRequest("invalid JSON body: "+err.Error(), "")
	}
	idemKey = api.ReadIdempotencyKey(r)
	reqHash = compiler.CanonicalJSONHash(body)
	return idemKey, reqHash, nil
}

func (h *Handler) readOptionalJSONBody(r *http.Request, dst any) error {
	body, err := api.ReadBodyOptional(r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) == "" {
		return nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return api.BadRequest("invalid JSON body: "+err.Error(), "")
	}
	return nil
}

func (h *Handler) writeErr(w http.ResponseWriter, err error) {
	api.WriteErr(w, err, h.deps.MapError)
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, v any) {
	api.WriteJSON(w, status, v)
}

func (h *Handler) writeCreatedOrReplay(w http.ResponseWriter, replayed bool, v any) {
	if replayed {
		w.Header().Set("X-Idempotency-Replayed", "true")
		api.WriteJSON(w, http.StatusOK, v)
		return
	}
	api.WriteJSON(w, http.StatusCreated, v)
}

func nameAndAction(r *http.Request) (name, action string) {
	tail := strings.Trim(chi.URLParam(r, "*"), "/")
	if tail == "" {
		tail = strings.Trim(chi.URLParam(r, "name"), "/")
	}
	if n, act, ok := strings.Cut(tail, "/"); ok && (act == "logs" || act == "exec" || act == "diagnose") {
		return n, act
	}
	if i := strings.LastIndex(tail, ":"); i >= 0 {
		return tail[:i], tail[i+1:]
	}
	return tail, ""
}

func (h *Handler) resolveInstanceTypeAndPool(ctx context.Context, itName, poolName string) (*compiler.ParsedInstanceType, *compiler.ParsedResourcePool, error) {
	if strings.TrimSpace(itName) == "" {
		return nil, nil, nil
	}
	if !h.deps.Cache.HasKind("workspace.scclabs.dev", "instancetypes") {
		return nil, nil, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    api.CodeCapabilityDisabled,
			Message: "instanceType requires workspace.scclabs.dev/InstanceType which is not installed",
			Hint:    "pass explicit resources: {cpu, memory, gpus} instead",
		}
	}
	itObj, err := h.deps.Cache.Get(ctx, cache.GVRInstanceTypes, "", itName)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, api.NotFound("InstanceType "+itName+" not found", "list flavors via GET /v1/instancetypes")
		}
		return nil, nil, err
	}
	parsed, err := compiler.ParseInstanceType(itObj)
	if err != nil {
		return nil, nil, err
	}

	var parsedPool *compiler.ParsedResourcePool
	poolsRaw, _ := h.deps.Cache.List(ctx, cache.GVRResourcePools, "")
	if poolName != "" {
		for i := range poolsRaw {
			if poolsRaw[i].GetName() == poolName {
				p := compiler.ParseResourcePool(&poolsRaw[i])
				parsedPool = &p
				break
			}
		}
		if parsedPool == nil {
			return nil, nil, api.NotFound("ResourcePool "+poolName+" not found", "")
		}
	} else {
		var parsedPools []compiler.ParsedResourcePool
		for i := range poolsRaw {
			parsedPools = append(parsedPools, compiler.ParseResourcePool(&poolsRaw[i]))
		}
		if matching, ok := compiler.PoolsForInstanceType(itName, parsedPools); ok {
			p := matching[0]
			parsedPool = &p
		}
	}
	return &parsed, parsedPool, nil
}

func (h *Handler) resolveModelMounts(ctx context.Context, defaultNS string, mounts []domainv1.ModelMountSpec) ([]compiler.ResolvedModelMount, error) {
	if len(mounts) == 0 {
		return nil, nil
	}
	if !h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelcaches") {
		return nil, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    api.CodeCapabilityDisabled,
			Message: "modelMounts require modelhub.scclabs.dev/ModelCache which is not installed",
			Hint:    "mount existing PVC volumes explicitly via volumes[]",
		}
	}
	resolved := make([]compiler.ResolvedModelMount, 0, len(mounts))
	for _, m := range mounts {
		ns := m.Namespace
		if ns == "" {
			ns = defaultNS
		}
		mc, err := h.deps.Cache.Get(ctx, cache.GVRModelCaches, ns, m.ModelCache)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil, api.NotFound("ModelCache "+m.ModelCache+" not found in namespace "+ns, "list models via GET /v1/namespaces/"+ns+"/models")
			}
			return nil, err
		}
		mode, _, _ := unstructured.NestedString(mc.Object, "status", "mountSpec", "mode")
		claimName, _, _ := unstructured.NestedString(mc.Object, "status", "mountSpec", "claimName")
		subPath, _, _ := unstructured.NestedString(mc.Object, "status", "mountSpec", "subPath")
		hostPath, _, _ := unstructured.NestedString(mc.Object, "status", "mountSpec", "hostPath")
		if claimName == "" {
			claimName, _, _ = unstructured.NestedString(mc.Object, "spec", "sharedFilesystem", "pvcName")
		}
		if claimName == "" && hostPath == "" {
			phase, _, _ := unstructured.NestedString(mc.Object, "status", "phase")
			return nil, &api.Error{
				Status:  http.StatusConflict,
				Code:    "MODEL_CACHE_NOT_READY",
				Message: "ModelCache " + m.ModelCache + " has no resolved mountSpec (phase: " + phase + ")",
				Hint:    "warm the model cache with POST /v1/namespaces/" + ns + "/models/" + m.ModelCache + ":cache and wait until Ready",
			}
		}
		resolved = append(resolved, compiler.ResolvedModelMount{
			ModelCache: m.ModelCache,
			MountPath:  m.MountPath,
			ClaimName:  claimName,
			SubPath:    subPath,
			Mode:       mode,
			HostPath:   hostPath,
		})
	}
	return resolved, nil
}

func (h *Handler) validateActiveVolumes(ctx context.Context, ns string, volNames []string, checkRWOConflict bool, excludeDevBox string) error {
	if len(volNames) == 0 {
		return nil
	}
	pvcs, err := h.deps.Cache.ListFresh(ctx, cache.GVRPVCs, ns)
	if err != nil {
		return err
	}
	rawByName := map[string]int{}
	for i := range pvcs {
		rawByName[pvcs[i].GetName()] = i
	}

	allDBs, _ := h.deps.Cache.List(ctx, cache.GVRDevBoxes, ns)
	var allTrain, allInfer []unstructured.Unstructured
	if h.deps.Cache.HasKind("trainjob.scclabs.dev", "traintasks") {
		allTrain, _ = h.deps.Cache.List(ctx, cache.GVRTrainTasks, ns)
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "inferenceservices") {
		allInfer, _ = h.deps.Cache.List(ctx, cache.GVRInferenceSvcs, ns)
	}
	allPods, _ := h.deps.Cache.List(ctx, cache.GVRPods, ns)

	for _, vn := range volNames {
		idx, ok := rawByName[vn]
		if !ok {
			return api.NotFound("volume "+vn+" not found in namespace "+ns, "create it with POST /v1/namespaces/"+ns+"/volumes")
		}
		pvc := &pvcs[idx]
		if compiler.IsTrashedPVC(pvc) {
			return &api.Error{
				Status:  http.StatusConflict,
				Code:    "VOLUME_TRASHED",
				Message: "volume " + vn + " is in the trash and cannot be mounted",
				Hint:    "restore it first with POST /v1/namespaces/" + ns + "/volumes/" + vn + ":restore",
			}
		}
		if checkRWOConflict {
			modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
			isRWO := len(modes) == 1 && modes[0] == "ReadWriteOnce"
			if isRWO {
				consumers := compiler.FindVolumeConsumers(vn, allDBs, allTrain, allInfer, allPods)
				for _, c := range consumers {
					if excludeDevBox != "" && c == "devbox/"+excludeDevBox {
						continue
					}
					return &api.Error{
						Status:  http.StatusConflict,
						Code:    api.CodeVolumeInUse,
						Message: "ReadWriteOnce volume " + vn + " is already mounted by " + c,
						Hint:    "stop " + c + " or use a ReadWriteMany volume",
					}
				}
			}
		}
	}
	return nil
}

// validateVolumeAccessForReplicas rejects ReadWriteOnce volumes for workloads
// that will run more than one pod, where Kubernetes would otherwise surface a
// Multi-Attach failure at scheduling time.
func (h *Handler) validateVolumeAccessForReplicas(ctx context.Context, ns string, volNames []string, replicas int) error {
	if replicas <= 1 || len(volNames) == 0 {
		return nil
	}
	pvcs, err := h.deps.Cache.ListFresh(ctx, cache.GVRPVCs, ns)
	if err != nil {
		return err
	}
	byName := make(map[string]*unstructured.Unstructured, len(pvcs))
	for i := range pvcs {
		byName[pvcs[i].GetName()] = &pvcs[i]
	}
	for _, vn := range volNames {
		pvc, ok := byName[vn]
		if !ok {
			continue
		}
		if compiler.IsReadWriteManyPVC(pvc) {
			continue
		}
		return &api.Error{
			Status:  http.StatusConflict,
			Code:    "VOLUME_RWO_MULTI_REPLICA",
			Message: "volume " + vn + " is not ReadWriteMany but the workload requests " + strconv.Itoa(replicas) + " pods",
			Hint:    "use a ReadWriteMany volume or reduce the workload to a single pod",
		}
	}
	return nil
}

func (h *Handler) kindFor(ctx context.Context, name string, fallback schema.GroupVersionResource, kindName string) *kinds.Kind {
	if h.deps.Cache != nil && h.deps.Cache.Kinds() != nil {
		if k, ok := h.deps.Cache.Kinds().Lookup(name); ok {
			return &k
		}
	}
	if h.deps.SyncDiscovery != nil {
		h.deps.SyncDiscovery(ctx, false)
	}
	return &kinds.Kind{
		Name:       strings.ToLower(kindName),
		Kind:       kindName,
		Group:      fallback.Group,
		Version:    fallback.Version,
		Plural:     fallback.Resource,
		Namespaced: true,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (h *Handler) resolveDefaultQueue(ctx context.Context, ns string) string {
	if !h.deps.Cache.HasKind("workspace.scclabs.dev", "workspaces") {
		return ""
	}
	list, err := h.deps.Cache.List(ctx, cache.GVRWorkspaces, "")
	if err != nil {
		return ""
	}
	for i := range list {
		ws := &list[i]
		sNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace")
		spNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace")
		if sNS == ns || spNS == ns || ws.GetName() == ns {
			if lq, _, _ := unstructured.NestedString(ws.Object, "status", "localQueue"); lq != "" {
				return lq
			}
		}
	}
	return ""
}
