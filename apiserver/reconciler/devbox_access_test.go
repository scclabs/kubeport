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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/ssa"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

type accessFake struct {
	mu      sync.Mutex
	objs    map[string]map[string]any // resource|ns|name
	applied map[string]string         // resource|ns|name -> fieldManager
}

func newAccessFake() *accessFake {
	return &accessFake{objs: map[string]map[string]any{}, applied: map[string]string{}}
}

func (f *accessFake) key(res, ns, name string) string { return res + "|" + ns + "|" + name }

func (f *accessFake) put(res, ns, name string, obj map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objs[f.key(res, ns, name)] = obj
}

func (f *accessFake) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		var res, ns, name string
		for i := range parts {
			if parts[i] == "namespaces" && i+2 < len(parts) {
				ns, res = parts[i+1], parts[i+2]
				if i+3 < len(parts) {
					name = parts[i+3]
				}
				break
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if res == "secrets" {
				obj, ok := f.objs[f.key(res, ns, name)]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","reason":"NotFound","code":404}`)
					return
				}
				_ = json.NewEncoder(w).Encode(obj)
				return
			}
			if name == "" {
				items := []any{}
				for k, v := range f.objs {
					fields := strings.Split(k, "|")
					if fields[0] == res && (ns == "" || fields[1] == ns) {
						items = append(items, v)
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
				return
			}
			obj, ok := f.objs[f.key(res, ns, name)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","reason":"NotFound","code":404}`)
				return
			}
			_ = json.NewEncoder(w).Encode(obj)
		case http.MethodPatch:
			raw, _ := io.ReadAll(r.Body)
			var patch map[string]any
			_ = json.Unmarshal(raw, &patch)
			meta, _ := patch["metadata"].(map[string]any)
			if meta == nil {
				meta = map[string]any{}
			}
			meta["uid"] = "uid-" + name
			if labels, ok := meta["labels"].(map[string]any); ok {
				_ = labels
			}
			patch["metadata"] = meta
			f.objs[f.key(res, ns, name)] = patch
			f.applied[f.key(res, ns, name)] = r.URL.Query().Get("fieldManager")
			_ = json.NewEncoder(w).Encode(patch)
		case http.MethodDelete:
			delete(f.objs, f.key(res, ns, name))
			delete(f.applied, f.key(res, ns, name))
			_, _ = io.WriteString(w, `{"kind":"Status","status":"Success"}`)
		}
	})
}

func accessTestDevBox() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata": map[string]any{
			"name":      "box-1",
			"namespace": "team-a",
			"uid":       "uid-box-1",
			"labels":    map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
		},
		"spec": map[string]any{
			"access": map[string]any{
				"ssh": map[string]any{
					"enabled":        true,
					"username":       "root",
					"authorizedKeys": []any{"ssh-ed25519 AAAAC3Nza user@laptop"},
				},
				"jupyter": map[string]any{"enabled": true, "port": int64(8888)},
				"ports": []any{
					map[string]any{"name": "tensorboard", "port": int64(6006), "protocol": "HTTP"},
					map[string]any{"name": "triton", "port": int64(8001), "protocol": "GRPC"},
				},
			},
		},
		"status": map[string]any{"serviceName": "box-1"},
	}}
}

const identityKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5 gateway-identity"

func TestProjectDevBoxAccessMergesIdentityAndProjectsRoutes(t *testing.T) {
	fake := newAccessFake()
	fake.put("secrets", "sshgw-system", compiler.DevBoxSSHIdentitySecretName, map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   map[string]any{"name": compiler.DevBoxSSHIdentitySecretName, "namespace": "sshgw-system"},
		"data":       map[string]any{compiler.DevBoxSSHIdentityPublicKey: base64.StdEncoding.EncodeToString([]byte(identityKey))},
	})
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	cfg := &rest.Config{Host: srv.URL}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cat := kinds.NewCatalog(
		kinds.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true},
		kinds.Kind{Name: "sshroute", Kind: "SSHRoute", Group: "sshgw.scclabs.dev", Version: "v1alpha1", Plural: "sshroutes", Namespaced: true},
		kinds.Kind{Name: "httproute", Kind: "HTTPRoute", Group: "gateway.networking.k8s.io", Version: "v1", Plural: "httproutes", Namespaced: true},
		kinds.Kind{Name: "grpcroute", Kind: "GRPCRoute", Group: "gateway.networking.k8s.io", Version: "v1", Plural: "grpcroutes", Namespaced: true},
		kinds.Kind{Name: "ingress", Kind: "Ingress", Group: "networking.k8s.io", Version: "v1", Plural: "ingresses", Namespaced: true},
	)
	store := cache.NewStore(&cache.StoreConfig{
		Kinds:                 cat,
		Dynamic:               dyn,
		Clientset:             cs,
		DevBoxSSHGateway:      "sshgw-system/default",
		DevBoxHTTPMode:        compiler.DevBoxHTTPModeGatewayAPI,
		DevBoxHTTPParentRef:   "gateway-system/default",
		DevBoxDomain:          "dev.example.com",
		DevBoxPublicHTTPSPort: 7443,
	})
	rec := New(&Config{Cache: store, SSA: ssa.NewExecutor(dyn), Clientset: cs})

	box := accessTestDevBox()
	if err := rec.ProjectDevBoxAccess(t.Context(), box); err != nil {
		t.Fatalf("ProjectDevBoxAccess: %v", err)
	}

	fake.mu.Lock()
	devbox := fake.objs[fake.key("devboxes", "team-a", "box-1")]
	keys, _, _ := unstructured.NestedStringSlice(devbox, "spec", "access", "ssh", "authorizedKeys")
	fieldManager := fake.applied[fake.key("devboxes", "team-a", "box-1")]
	route := fake.objs[fake.key("sshroutes", "team-a", "box-1")]
	hasJupyter := fake.objs[fake.key("httproutes", "team-a", "box-1")] != nil
	hasTensorboard := fake.objs[fake.key("httproutes", "team-a", "box-1-tensorboard")] != nil
	hasTriton := fake.objs[fake.key("grpcroutes", "team-a", "box-1-triton-grpc")] != nil
	fake.mu.Unlock()

	if !contains(keys, "ssh-ed25519 AAAAC3Nza user@laptop") || !contains(keys, identityKey) {
		t.Fatalf("authorizedKeys = %q, want user key and identity key %q", keys, identityKey)
	}
	if fieldManager != wellknown.FieldManagerProjection {
		t.Fatalf("DevBox merge used field manager %q", fieldManager)
	}
	if route == nil {
		t.Fatal("expected same-named SSHRoute")
	}
	rules, _, _ := unstructured.NestedSlice(route, "spec", "rules")
	routeKeys, _, _ := unstructured.NestedStringSlice(rules[0].(map[string]any), "authorizedKeys")
	if contains(routeKeys, identityKey) {
		t.Fatalf("gateway identity key must not be a client key: %v", routeKeys)
	}
	backends, _, _ := unstructured.NestedSlice(rules[0].(map[string]any), "backendRefs")
	backend, _ := backends[0].(map[string]any)["name"].(string)
	if backend != "box-1" {
		t.Fatalf("route backend = %q", backend)
	}
	if !hasJupyter || !hasTensorboard || !hasTriton {
		t.Fatalf("companion routes missing: jupyter=%v tensorboard=%v triton=%v", hasJupyter, hasTensorboard, hasTriton)
	}

	// Removing the custom ports prunes their companions but keeps Jupyter.
	updated := box.DeepCopy()
	_ = unstructured.SetNestedSlice(updated.Object, nil, "spec", "access", "ports")
	if err := rec.ProjectDevBoxAccess(t.Context(), updated); err != nil {
		t.Fatalf("second projection: %v", err)
	}
	fake.mu.Lock()
	tensorboardLeft := fake.objs[fake.key("httproutes", "team-a", "box-1-tensorboard")] != nil
	tritonLeft := fake.objs[fake.key("grpcroutes", "team-a", "box-1-triton-grpc")] != nil
	jupyterLeft := fake.objs[fake.key("httproutes", "team-a", "box-1")] != nil
	fake.mu.Unlock()
	if tensorboardLeft {
		t.Fatal("tensorboard HTTPRoute was not pruned")
	}
	if tritonLeft {
		t.Fatal("triton GRPCRoute was not pruned")
	}
	if !jupyterLeft {
		t.Fatal("Jupyter HTTPRoute was pruned")
	}

	// Disabling SSH withdraws the SSHRoute.
	noSSH := updated.DeepCopy()
	_ = unstructured.SetNestedField(noSSH.Object, false, "spec", "access", "ssh", "enabled")
	if err := rec.ProjectDevBoxAccess(t.Context(), noSSH); err != nil {
		t.Fatalf("third projection: %v", err)
	}
	fake.mu.Lock()
	routeLeft := fake.objs[fake.key("sshroutes", "team-a", "box-1")] != nil
	fake.mu.Unlock()
	if routeLeft {
		t.Fatal("SSHRoute was not withdrawn after SSH was disabled")
	}
}

func TestProjectDevBoxAccessWithdrawsIdentityOnRotation(t *testing.T) {
	box := accessTestDevBox()
	box.SetAnnotations(map[string]string{compiler.AnnotationDevBoxSSHIdentityHash: identityHash("old-gateway-key")})
	keys, _, _ := unstructured.NestedStringSlice(box.Object, "spec", "access", "ssh", "authorizedKeys")
	keys = append(keys, "old-gateway-key")
	_ = unstructured.SetNestedStringSlice(box.Object, keys, "spec", "access", "ssh", "authorizedKeys")

	patch, userKeys := compiler.DevBoxAuthorizedKeysPatch(box, "new-gateway-key")
	merged, _, _ := unstructured.NestedStringSlice(patch.Object, "spec", "access", "ssh", "authorizedKeys")
	if contains(merged, "old-gateway-key") {
		t.Fatalf("rotated identity key was kept: %v", merged)
	}
	if !contains(merged, "new-gateway-key") || len(userKeys) != 1 {
		t.Fatalf("merged = %v, userKeys = %v", merged, userKeys)
	}
}

func identityHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
