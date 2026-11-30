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

func TestReconcilerHealsStaleFileServerAndMissingSSHRoute(t *testing.T) {
	var mu sync.Mutex
	var appliedFS map[string]any
	var appliedRoute map[string]any
	failNextFS := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/team-a/persistentvolumeclaims":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1","kind":"PersistentVolumeClaimList",
				"items":[
					{"metadata":{"name":"vol-active","namespace":"team-a","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver","kubeport.scclabs.dev/volume-state":"Active","kubeport.scclabs.dev/volume-role":"data"}}},
					{"metadata":{"name":"vol-trashed","namespace":"team-a","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver","kubeport.scclabs.dev/volume-state":"Trashed","fileserver.scclabs.dev/ignore":"true"}}}
				]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default":
			_, _ = w.Write([]byte(`{"apiVersion":"fileserver.scclabs.dev/v1alpha1","kind":"FileServer","metadata":{"name":"default","namespace":"team-a","labels":{"kubeport.scclabs.dev/managed-by":"kp-apiserver"}},"spec":{"volumeMounts":[{"name":"vol-trashed","claimName":"vol-trashed"}]}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/fileserver.scclabs.dev/v1alpha1/namespaces/team-a/fileservers/default":
			if failNextFS {
				failNextFS = false
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &appliedFS)
			_ = json.NewEncoder(w).Encode(appliedFS)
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
			_ = json.Unmarshal(raw, &appliedRoute)
			_ = json.NewEncoder(w).Encode(appliedRoute)
		default:
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		}
	}))
	defer srv.Close()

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
	rec := New(&Config{Cache: store, SSA: ssa.NewExecutor(dyn)})

	// First attempt fails transiently on FileServer.
	if err := rec.ReconcileNamespace(t.Context(), "team-a"); err == nil {
		t.Fatal("expected injected FileServer error on first pass")
	}

	// Second pass heals FileServer (unmounting vol-trashed, keeping vol-active) and heals missing SSHRoute.
	if err := rec.ReconcileNamespace(t.Context(), "team-a"); err != nil {
		t.Fatalf("second ReconcileNamespace failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if appliedFS == nil {
		t.Fatal("expected FileServer to be healed on retry")
	}
	mounts, _, _ := unstructured.NestedSlice(appliedFS, "spec", "volumeMounts")
	if len(mounts) != 1 || mounts[0].(map[string]any)["claimName"] != "vol-active" {
		t.Fatalf("expected only vol-active mounted after healing, got %v", mounts)
	}
	if appliedRoute == nil || appliedRoute["metadata"].(map[string]any)["name"] != "box-1" {
		t.Fatalf("expected companion SSHRoute box-1 healed, got %v", appliedRoute)
	}
}
