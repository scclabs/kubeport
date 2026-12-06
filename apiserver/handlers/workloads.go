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
	"net/http"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
)

type workloadTarget struct {
	feature string
	kind    string
	gvr     schema.GroupVersionResource
}

var workloadTargets = map[string]workloadTarget{
	"devboxes":          {feature: "devboxes", kind: "DevBox", gvr: cache.GVRDevBoxes},
	"imagebuilds":       {feature: "imageBuilds", kind: "ImageBuild", gvr: cache.GVRImageBuilds},
	"traintasks":        {feature: "trainTasks", kind: "TrainTask", gvr: cache.GVRTrainTasks},
	"traintaskgroups":   {feature: "trainTaskGroups", kind: "TrainTaskGroup", gvr: cache.GVRTrainTaskGroups},
	"benchmarks":        {feature: "benchmarks", kind: "BenchmarkSuite", gvr: cache.GVRBenchmarkSuites},
	"benchmarksuites":   {feature: "benchmarks", kind: "BenchmarkSuite", gvr: cache.GVRBenchmarkSuites},
	"inferenceservices": {feature: "inferences", kind: "InferenceService", gvr: cache.GVRInferenceSvcs},
}

// WorkloadOps returns a handler serving :logs, :exec, and :diagnose for one
// workload collection (devboxes, imagebuilds, traintasks, traintaskgroups,
// benchmarks/benchmarksuites, inferenceservices).
//
// Resource CRUD and status reads use native CRDs via the zero-translation
// aggregation endpoints (/v1/namespaces/{namespace}/{resource} or /v1/k8s/...).
func (h *Handler) WorkloadOps(collection string) http.HandlerFunc {
	target, ok := workloadTargets[collection]
	if !ok {
		return func(w http.ResponseWriter, r *http.Request) {
			h.writeErr(w, api.NotFound("no such endpoint: "+r.URL.Path, ""))
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := h.caller(w, r)
		if !ok {
			return
		}
		ns, ok := h.requireNamespace(w, r, p)
		if !ok {
			return
		}
		if !h.requireFeature(w, r, target.feature) {
			return
		}

		name, action := nameAndAction(r)
		if name == "" || action == "" {
			h.writeErr(w, api.NotFound("no such endpoint: "+r.URL.Path,
				"use /v1/k8s/apis/"+target.gvr.Group+"/"+target.gvr.Version+"/namespaces/"+ns+"/"+target.gvr.Resource+" for CRD CRUD; gateway exposes :logs, :exec, and :diagnose"))
			return
		}
		gvr := h.deps.Cache.ResolveGVR(target.gvr.Group, target.gvr.Resource, target.gvr)
		switch action {
		case "logs":
			if r.Method != http.MethodGet {
				h.writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), target.kind, gvr, target.kind), name, ns)
		case "exec":
			if r.Method != http.MethodPost {
				h.writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			if !p.CanWriteNamespace(ns) {
				h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot exec into workloads", "runner or admin role is required"))
				return
			}
			h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), target.kind, gvr, target.kind), name, ns)
		case "diagnose":
			if r.Method != http.MethodGet {
				h.writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			h.handleDiagnose(w, r, p, ns, target.kind, gvr, name)
		default:
			h.writeErr(w, api.NotFound("no such action :"+action,
				"supported troubleshooting actions are :logs, :exec, and :diagnose"))
		}
	}
}
