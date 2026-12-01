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

package reconciler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/ssa"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// fakeCluster is a minimal API server double: it serves one namespace's
// FileServer/default (or 404), records every apply payload, and lists a single
// DevBox whose SSHRoute is missing.
type fakeCluster struct {
	mu        sync.Mutex
	fileSrv   string // JSON returned by GET; empty means NotFound
	fsPatches []map[string]any
	route     map[string]any
}

func (f *fakeCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default":
		if f.fileSrv == "" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":404,"reason":"NotFound","details":{"name":"default","group":"fileserver.scclabs.dev","kind":"fileservers"},"message":"fileservers \"default\" not found"}`))
			return
		}
		_, _ = w.Write([]byte(f.fileSrv))
	case r.Method == http.MethodPatch && r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default":
		raw, _ := io.ReadAll(r.Body)
		var applied map[string]any
		_ = json.Unmarshal(raw, &applied)
		f.fsPatches = append(f.fsPatches, applied)
		_ = json.NewEncoder(w).Encode(applied)
	case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
		_, _ = w.Write([]byte(`{
			"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBoxList",
			"items":[{
				"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox",
				"metadata":{"name":"box-1","namespace":"team-a","uid":"u-1","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver"}},
				"spec":{"access":{"ssh":{"enabled":true,"authorizedKeys":["ssh-ed25519 AAAA test"]}}}
			}]
		}`))
	case r.Method == http.MethodPatch && r.URL.Path == "/apis/sshgw.scclabs.dev/v1alpha1/namespaces/team-a/sshroutes/box-1":
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &f.route)
		_ = json.NewEncoder(w).Encode(f.route)
	default:
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}
}

func newReconciler(t *testing.T, f *fakeCluster) *Reconciler {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	dyn, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	cat := kinds.NewCatalog(
		kinds.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true},
		kinds.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true},
		kinds.Kind{Name: "sshroute", Kind: "SSHRoute", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Plural: "sshroutes", Namespaced: true},
	)
	store := cache.NewStore(&cache.StoreConfig{
		Kinds:            cat,
		Dynamic:          dyn,
		DevBoxSSHGateway: "kubeport-system/default",
	})
	return New(&Config{Cache: store, SSA: ssa.NewExecutor(dyn)})
}

// D2=B: the periodic sweep heals DevBox companions only. The namespace
// FileServer belongs to the fileserver operator, so a sweep must not write it
// even when a legacy object still carries explicit mounts.
func TestReconcileNamespaceLeavesFileServerToTheOperator(t *testing.T) {
	f := &fakeCluster{fileSrv: `{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver"}},"spec":{"authMode":"External","volumeMounts":[{"name":"vol-active","claimName":"vol-active"}]}}`}
	rec := newReconciler(t, f)
	if err := rec.ReconcileNamespace(t.Context(), "team-a"); err != nil {
		t.Fatalf("ReconcileNamespace failed: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fsPatches) != 0 {
		t.Fatalf("sweep wrote the FileServer: %v", f.fsPatches)
	}
	if f.route == nil || f.route["metadata"].(map[string]any)["name"] != "box-1" {
		t.Fatalf("expected companion SSHRoute box-1 healed, got %v", f.route)
	}
}

func TestEnsureManagedFileServerCreatesMountlessSingleton(t *testing.T) {
	f := &fakeCluster{}
	rec := newReconciler(t, f)
	if err := rec.EnsureManagedFileServer(t.Context(), "team-a"); err != nil {
		t.Fatalf("EnsureManagedFileServer failed: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fsPatches) != 1 {
		t.Fatalf("apply count = %d, want 1", len(f.fsPatches))
	}
	spec, _ := f.fsPatches[0]["spec"].(map[string]any)
	if spec["authMode"] != "External" {
		t.Fatalf("authMode = %v, want the External default", spec["authMode"])
	}
	if _, found := spec["volumeMounts"]; found {
		t.Fatal("created singleton must omit volumeMounts so auto-discovery activates")
	}
}

func TestEnsureManagedFileServerClearsLegacyMountsOnce(t *testing.T) {
	f := &fakeCluster{fileSrv: `{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver"}},"spec":{"authMode":"Token","idleTimeout":"10m","volumeMounts":[{"name":"vol-active","claimName":"vol-active"}]}}`}
	rec := newReconciler(t, f)
	if err := rec.EnsureManagedFileServer(t.Context(), "team-a"); err != nil {
		t.Fatalf("EnsureManagedFileServer failed: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fsPatches) != 1 {
		t.Fatalf("apply count = %d, want 1", len(f.fsPatches))
	}
	spec, _ := f.fsPatches[0]["spec"].(map[string]any)
	mounts, found, _ := unstructured.NestedSlice(map[string]any{"spec": spec}, "spec", "volumeMounts")
	if !found || len(mounts) != 0 {
		t.Fatalf("volumeMounts = %v, want an explicit empty list", mounts)
	}
	// The whole spec is re-applied, otherwise SSA would prune the fields the
	// projection manager owns and the payload omits.
	if spec["authMode"] != "Token" || spec["idleTimeout"] != "10m" {
		t.Fatalf("legacy spec lost: %v", spec)
	}
}

func TestEnsureManagedFileServerLeavesForeignSingletonAlone(t *testing.T) {
	f := &fakeCluster{fileSrv: `{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a"},"spec":{"volumeMounts":[{"name":"manual","claimName":"manual"}]}}`}
	rec := newReconciler(t, f)
	if err := rec.EnsureManagedFileServer(t.Context(), "team-a"); err != nil {
		t.Fatalf("EnsureManagedFileServer failed: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fsPatches) != 0 {
		t.Fatalf("must not touch an unmanaged FileServer: %v", f.fsPatches)
	}
}

func TestPruneLegacyFileServerMountsDoesNotCreate(t *testing.T) {
	f := &fakeCluster{}
	rec := newReconciler(t, f)
	if err := rec.PruneLegacyFileServerMounts(t.Context(), "team-a"); err != nil {
		t.Fatalf("PruneLegacyFileServerMounts failed: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fsPatches) != 0 {
		t.Fatalf("delete paths must not resurrect the singleton: %v", f.fsPatches)
	}
}
