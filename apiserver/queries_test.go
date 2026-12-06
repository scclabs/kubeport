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
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestWorkspaceSummaryPrefersExplicitNamespaceDeterministically(t *testing.T) {
	listMapping := map[schema.GroupVersionResource]string{
		cache.GVRNamespaces:   "NamespaceList",
		cache.GVRPods:         "PodList",
		cache.GVRServices:     "ServiceList",
		cache.GVRPVCs:         "PersistentVolumeClaimList",
		cache.GVREvents:       "EventList",
		cache.GVRNodes:        "NodeList",
		cache.GVRConfigMaps:   "ConfigMapList",
		cache.GVRStorageClass: "StorageClassList",
		cache.GVRReplicaSets:  "ReplicaSetList",
		cache.GVRStatefulSets: "StatefulSetList",
		cache.GVRDeployments:  "DeploymentList",
		cache.GVRJobs:         "JobList",
		cache.GVRWorkspaces:   "WorkspaceList",
	}

	wsNamed := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "acme"},
		"spec":       map[string]any{"displayName": "by-name"},
	}}
	wsExplicitStatus := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-explicit"},
		"spec":       map[string]any{"displayName": "by-status"},
		"status":     map[string]any{"namespace": "acme"},
	}}
	wsExplicitSpec := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-spec"},
		"spec":       map[string]any{"namespace": "beta", "displayName": "by-spec"},
	}}
	wsRenamedSameName := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "beta"},
		"spec":       map[string]any{"namespace": "beta-real"},
	}}

	// Add extra unrelated workspaces so informer map iteration visits items in
	// non-deterministic order on every run.
	objs := []runtime.Object{wsNamed, wsExplicitStatus, wsExplicitSpec, wsRenamedSameName}
	for i := range 20 {
		objs = append(objs, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata":   map[string]any{"name": fmt.Sprintf("unrelated-%02d", i)},
			"status":     map[string]any{"namespace": fmt.Sprintf("ns-%02d", i)},
		}})
	}

	cat := kinds.NewCatalog(kinds.Kind{
		Name: "workspace", Kind: "Workspace", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "workspaces",
	})
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listMapping, objs...)
	st := cache.NewStore(&cache.StoreConfig{
		ClusterName: "test",
		Kinds:       cat,
		Dynamic:     dyn,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st.Start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if items, err := st.List(ctx, cache.GVRWorkspaces, ""); err == nil && len(items) == len(objs) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	srv := &Server{cache: st}

	// Explicit status.namespace ("ws-explicit") must win over name-only ("acme")
	// deterministically across repeated informer map iterations.
	for i := range 50 {
		got := srv.workspaceSummary(ctx, "acme")
		if got == nil || got["name"] != "ws-explicit" {
			t.Fatalf("iter %d: workspaceSummary(acme) = %+v, want name=ws-explicit", i, got)
		}
		gotBeta := srv.workspaceSummary(ctx, "beta")
		if gotBeta == nil || gotBeta["name"] != "ws-spec" {
			t.Fatalf("iter %d: workspaceSummary(beta) = %+v, want name=ws-spec", i, gotBeta)
		}
	}

	// Workspace named "gamma" whose spec.namespace is "gamma-team" must not claim "gamma".
	// Falling back to name-only still works when no explicit namespace is set.
	dynOnlyName := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listMapping,
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata":   map[string]any{"name": "gamma"},
			"spec":       map[string]any{"namespace": "gamma-team"},
		}},
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata":   map[string]any{"name": "delta"},
		}},
	)
	srvFallback := &Server{cache: cache.NewStore(&cache.StoreConfig{Kinds: cat, Dynamic: dynOnlyName})}
	if got := srvFallback.workspaceSummary(t.Context(), "gamma"); got != nil {
		t.Fatalf("workspace with different spec.namespace must not match by name: %+v", got)
	}
	if got := srvFallback.workspaceSummary(t.Context(), "delta"); got == nil || got["name"] != "delta" {
		t.Fatalf("name-only fallback = %+v, want name=delta", got)
	}
}
