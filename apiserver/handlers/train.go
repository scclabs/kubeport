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

package handlers

import (
	"context"
	"maps"
	"net/http"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// TrainTasksCollection handles /v1/namespaces/{namespace}/traintasks[/{name}[:action]].
func (h *Handler) TrainTasksCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "trainTasks") {
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		h.listTrainTasks(w, r, ns)
	case r.Method == http.MethodPost && name == "":
		h.createTrainTask(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		tt, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRTrainTasks, ns, name)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, compiler.ProjectTrainTaskView(tt))
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "TrainTask", cache.GVRTrainTasks, "TrainTask"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "TrainTask", cache.GVRTrainTasks, "TrainTask"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "TrainTask", cache.GVRTrainTasks, name)
	case r.Method == http.MethodPost && name != "" && action == "stop":
		h.stopTrainTask(w, r, p, ns, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteNamespacedGVR(w, r, p, cache.GVRTrainTasks, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) listTrainTasks(w http.ResponseWriter, r *http.Request, ns string) {
	items, err := h.deps.Cache.List(r.Context(), cache.GVRTrainTasks, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	views := make([]domainv1.TrainTaskView, 0, len(items))
	for i := range items {
		views = append(views, compiler.ProjectTrainTaskView(&items[i]))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "TrainTask", "items": views, "total": len(views)})
}

func (h *Handler) createTrainTask(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.TrainTaskCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	volNames := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volNames = append(volNames, v.Name)
	}
	if err := h.validateActiveVolumes(r.Context(), ns, volNames, true, ""); err != nil {
		h.writeErr(w, err)
		return
	}
	workers := req.Workers
	if workers <= 0 {
		workers = 1
	}
	if err := h.validateVolumeAccessForReplicas(r.Context(), ns, volNames, workers); err != nil {
		h.writeErr(w, err)
		return
	}
	it, pool, err := h.resolveInstanceTypeAndPool(r.Context(), req.InstanceType, req.ResourcePool)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	models, err := h.resolveModelMounts(r.Context(), ns, req.ModelMounts)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	defaultQueue := h.resolveDefaultQueue(r.Context(), ns)
	coreObj, itObj, err := compiler.CompileTrainTask(ns, &req, it, pool, models, defaultQueue, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}

	// TrainTask compute fields are immutable within a runID, so include itSpec in
	// the initial CreateOrReplay payload before claiming itSpec ownership via SSA.
	initialObj := coreObj.DeepCopy()
	if cSpec, ok, _ := unstructured.NestedMap(initialObj.Object, "spec"); ok {
		if itSpec, ok, _ := unstructured.NestedMap(itObj.Object, "spec"); ok {
			maps.Copy(cSpec, itSpec)
			_ = unstructured.SetNestedMap(initialObj.Object, cSpec, "spec")
		}
	}

	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	createdCore, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRTrainTasks, ns, initialObj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if replayed {
		h.writeCreatedOrReplay(w, true, compiler.ProjectTrainTaskView(createdCore))
		return
	}
	applied, err := exec.ApplyInstanceType(r.Context(), cache.GVRTrainTasks, ns, itObj)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeCreatedOrReplay(w, false, compiler.ProjectTrainTaskView(applied))
}

func (h *Handler) stopTrainTask(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patched, err := exec.MergePatch(r.Context(), cache.GVRTrainTasks, ns, name, map[string]any{
		"spec": map[string]any{
			"desiredState": "Stopped",
			"suspend":      true,
		},
	})
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, compiler.ProjectTrainTaskView(patched))
}

// TrainTaskGroupsCollection handles /v1/namespaces/{namespace}/traintaskgroups[/{name}].
func (h *Handler) TrainTaskGroupsCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "trainTaskGroups") {
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		items, err := h.deps.Cache.List(r.Context(), cache.GVRTrainTaskGroups, ns)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		views := make([]domainv1.TrainTaskGroupView, 0, len(items))
		for i := range items {
			views = append(views, compiler.ProjectTrainTaskGroupView(&items[i]))
		}
		attachGroupTrials(views, h.loadGroupTrials(r.Context(), ns))
		h.writeJSON(w, http.StatusOK, map[string]any{"kind": "TrainTaskGroup", "items": views, "total": len(views)})
	case r.Method == http.MethodPost && name == "":
		h.createTrainTaskGroup(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		grp, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRTrainTaskGroups, ns, name)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		views := []domainv1.TrainTaskGroupView{compiler.ProjectTrainTaskGroupView(grp)}
		attachGroupTrials(views, h.loadGroupTrials(r.Context(), ns))
		h.writeJSON(w, http.StatusOK, views[0])
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "TrainTaskGroup", cache.GVRTrainTaskGroups, "TrainTaskGroup"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "TrainTaskGroup", cache.GVRTrainTaskGroups, "TrainTaskGroup"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "TrainTaskGroup", cache.GVRTrainTaskGroups, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteNamespacedGVR(w, r, p, cache.GVRTrainTaskGroups, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) createTrainTaskGroup(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.TrainTaskGroupCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	defaultQueue := h.resolveDefaultQueue(r.Context(), ns)
	resolveSpec := func(tr *domainv1.TrainTaskCreateRequest) (map[string]any, error) {
		volNames := make([]string, 0, len(tr.Volumes))
		for _, v := range tr.Volumes {
			volNames = append(volNames, v.Name)
		}
		if vErr := h.validateActiveVolumes(r.Context(), ns, volNames, true, ""); vErr != nil {
			return nil, vErr
		}
		replicas := tr.Workers
		if replicas <= 0 {
			replicas = 1
		}
		if vErr := h.validateVolumeAccessForReplicas(r.Context(), ns, volNames, replicas); vErr != nil {
			return nil, vErr
		}
		it, pool, iErr := h.resolveInstanceTypeAndPool(r.Context(), tr.InstanceType, tr.ResourcePool)
		if iErr != nil {
			return nil, iErr
		}
		models, mErr := h.resolveModelMounts(r.Context(), ns, tr.ModelMounts)
		if mErr != nil {
			return nil, mErr
		}
		coreSpec, itSpec, cErr := compiler.CompileTrainTaskSpec(tr, it, pool, models, defaultQueue)
		if cErr != nil {
			return nil, cErr
		}
		merged := make(map[string]any, len(coreSpec)+len(itSpec))
		maps.Copy(merged, coreSpec)
		maps.Copy(merged, itSpec)
		return merged, nil
	}

	grpObj, err := compiler.CompileTrainTaskGroup(ns, &req, resolveSpec, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRTrainTaskGroups, ns, grpObj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeCreatedOrReplay(w, replayed, compiler.ProjectTrainTaskGroupView(created))
}

// BenchmarksCollection handles /v1/namespaces/{namespace}/benchmarks[/{name}].
func (h *Handler) BenchmarksCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "benchmarks") {
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		items, err := h.deps.Cache.List(r.Context(), cache.GVRBenchmarkSuites, ns)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		views := make([]domainv1.BenchmarkView, 0, len(items))
		for i := range items {
			views = append(views, compiler.ProjectBenchmarkView(&items[i]))
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"kind": "BenchmarkSuite", "items": views, "total": len(views)})
	case r.Method == http.MethodPost && name == "":
		h.createBenchmark(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		bm, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRBenchmarkSuites, ns, name)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, compiler.ProjectBenchmarkView(bm))
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "BenchmarkSuite", cache.GVRBenchmarkSuites, "BenchmarkSuite"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "BenchmarkSuite", cache.GVRBenchmarkSuites, "BenchmarkSuite"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "BenchmarkSuite", cache.GVRBenchmarkSuites, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteNamespacedGVR(w, r, p, cache.GVRBenchmarkSuites, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) createBenchmark(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.BenchmarkCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	volNames := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volNames = append(volNames, v.Name)
	}
	if err := h.validateActiveVolumes(r.Context(), ns, volNames, true, ""); err != nil {
		h.writeErr(w, err)
		return
	}
	replicas := req.Nodes
	for _, w := range req.WorkerCounts {
		if w > replicas {
			replicas = w
		}
	}
	if err := h.validateVolumeAccessForReplicas(r.Context(), ns, volNames, replicas); err != nil {
		h.writeErr(w, err)
		return
	}
	it, pool, err := h.resolveInstanceTypeAndPool(r.Context(), req.InstanceType, req.ResourcePool)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	obj, err := compiler.CompileBenchmarkSuite(ns, &req, it, pool, h.resolveDefaultQueue(r.Context(), ns), api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRBenchmarkSuites, ns, obj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeCreatedOrReplay(w, replayed, compiler.ProjectBenchmarkView(created))
}

// loadGroupTrials groups child TrainTask trials by their owning TrainTaskGroup.
func (h *Handler) loadGroupTrials(ctx context.Context, ns string) map[string][]domainv1.TrainTaskTrialView {
	out := map[string][]domainv1.TrainTaskTrialView{}
	tasks, err := h.deps.Cache.List(ctx, cache.GVRTrainTasks, ns)
	if err != nil {
		return out
	}
	for i := range tasks {
		task := &tasks[i]
		owner := ""
		for _, ref := range task.GetOwnerReferences() {
			if ref.Kind == "TrainTaskGroup" {
				owner = ref.Name
				break
			}
		}
		if owner == "" {
			continue
		}
		view := compiler.ProjectTrainTaskView(task)
		out[owner] = append(out[owner], domainv1.TrainTaskTrialView{
			Name:         view.Name,
			Phase:        view.Phase,
			DesiredState: view.DesiredState,
			Message:      view.Message,
		})
	}
	return out
}

func attachGroupTrials(views []domainv1.TrainTaskGroupView, trials map[string][]domainv1.TrainTaskTrialView) {
	for i := range views {
		views[i].Trials = trials[views[i].Name]
	}
}

func (h *Handler) deleteNamespacedGVR(w http.ResponseWriter, r *http.Request, p *identity.Principal, gvr schema.GroupVersionResource, ns, name string) {
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	deleted, err := exec.DeleteIfExists(r.Context(), gvr, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"name": name, "namespace": ns, "deleted": deleted})
}
