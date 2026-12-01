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

package integration_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	fakedisc "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/openapi"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/server"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const (
	intAdminSecret  = "kp_sk_integration_admin"
	intTenantSecret = "kp_sk_integration_tenant"
)

type fakeK8sCluster struct {
	mu       sync.Mutex
	objs     map[string]map[string]any // key: resource|ns|name
	ssaParts map[string]map[string]map[string]any
	uidSeq   int
	genSeq   int64
	failFS   bool
}

func newFakeK8sCluster(withVolTrash bool) *fakeK8sCluster {
	c := &fakeK8sCluster{
		objs:     map[string]map[string]any{},
		ssaParts: map[string]map[string]map[string]any{},
	}
	c.seed("namespaces", "", "team-a", map[string]any{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata":   map[string]any{"name": "team-a"},
	})
	c.seed("storageclasses", "", "block-nvme", map[string]any{
		"apiVersion": "storage.k8s.io/v1",
		"kind":       "StorageClass",
		"metadata": map[string]any{
			"name":        "block-nvme",
			"annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"},
		},
	})
	c.seed("storageclasses", "", "shared-fs", map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"metadata":    map[string]any{"name": "shared-fs"},
		"provisioner": "cephfs.csi.ceph.com",
	})
	c.seed("sshgateways", "kubeport-system", "default", map[string]any{
		"apiVersion": "sshgw.scclabs.dev/v1alpha1",
		"kind":       "SSHGateway",
		"metadata":   map[string]any{"name": "default", "namespace": "kubeport-system"},
		"spec":       map[string]any{"listeners": []any{map[string]any{"name": "ssh", "port": int64(2222)}}},
		"status":     map[string]any{"addresses": []any{"ssh.example.com"}},
	})
	c.seed("instancetypes", "", "gpu-5090-rdma-1x", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "InstanceType",
		"metadata":   map[string]any{"name": "gpu-5090-rdma-1x"},
		"spec": map[string]any{
			"cpu":           int64(16),
			"memory":        "64Gi",
			"gpu":           int64(1),
			"gpuType":       "NVIDIA-GeForce-RTX-5090",
			"rdma":          true,
			"systemDiskGiB": int64(80),
			"nodeSelector":  map[string]any{"gpu": "5090"},
			"toleration":    map[string]any{"key": "nvidia.com/gpu", "operator": "Exists", "effect": "NoSchedule"},
		},
	})
	c.seed("instancetypes", "", "cpu-2c7g", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "InstanceType",
		"metadata":   map[string]any{"name": "cpu-2c7g"},
		"spec": map[string]any{
			"cpu":           int64(2),
			"memory":        "7Gi",
			"gpu":           int64(0),
			"systemDiskGiB": int64(50),
		},
	})
	if withVolTrash {
		c.seed("configmaps", "kubeport-system", "workspace-platform", map[string]any{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   map[string]any{"name": "workspace-platform", "namespace": "kubeport-system"},
			"data":       map[string]any{"config.yaml": "trashRetention: 24h\nstorage:\n  defaultStorageClass: block-nvme\n  sharedVolume:\n    storageClassName: shared-fs\n"},
		})
	}
	return c
}

func (c *fakeK8sCluster) key(res, ns, name string) string {
	return res + "|" + ns + "|" + name
}

func (c *fakeK8sCluster) seed(res, ns, name string, obj map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.uidSeq++
	c.genSeq++
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["uid"] = "uid-" + name
	meta["generation"] = c.genSeq
	obj["metadata"] = meta
	c.objs[c.key(res, ns, name)] = obj
}

func (c *fakeK8sCluster) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = io.WriteString(w, `{"gitVersion":"v1.32.0"}`)
			return
		}
		if r.URL.Path == "/openapi/v3" {
			_, _ = io.WriteString(w, `{"paths":{}}`)
			return
		}

		res, ns, name := parseK8sPath(r.URL.Path)
		c.mu.Lock()
		defer c.mu.Unlock()

		switch r.Method {
		case http.MethodGet:
			if name == "" {
				items := []any{}
				for k, v := range c.objs {
					parts := strings.Split(k, "|")
					if parts[0] == res && (ns == "" || parts[1] == ns) {
						items = append(items, deepCloneMap(v))
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
				return
			}
			obj, ok := c.objs[c.key(res, ns, name)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"kind": "Status", "apiVersion": "v1", "status": "Failure",
					"reason": "NotFound", "code": 404, "message": res + " " + name + " not found",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(deepCloneMap(obj))

		case http.MethodDelete:
			k := c.key(res, ns, name)
			if _, ok := c.objs[k]; !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "status": "Failure", "reason": "NotFound", "code": 404})
				return
			}
			delete(c.objs, k)
			delete(c.ssaParts, k)
			_, _ = io.WriteString(w, `{"kind":"Status","status":"Success"}`)

		case http.MethodPatch:
			if res == "fileservers" && c.failFS {
				c.failFS = false
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","message":"simulated transient failure","code":500}`)
				return
			}
			rawBody, _ := io.ReadAll(r.Body)
			var patchMap map[string]any
			if strings.Contains(r.Header.Get("Content-Type"), "apply-patch+yaml") {
				_ = yaml.Unmarshal(rawBody, &patchMap)
			} else {
				_ = json.Unmarshal(rawBody, &patchMap)
			}
			fm := r.URL.Query().Get("fieldManager")
			k := c.key(res, ns, name)
			if strings.Contains(r.Header.Get("Content-Type"), "apply-patch+yaml") && fm != "" {
				parts := c.ssaParts[k]
				if parts == nil {
					parts = map[string]map[string]any{}
					c.ssaParts[k] = parts
				}
				parts[fm] = deepCloneMap(patchMap)
				merged := map[string]any{}
				for _, part := range parts {
					deepMergeMap(merged, part)
				}
				c.genSeq++
				meta, _ := merged["metadata"].(map[string]any)
				if meta == nil {
					meta = map[string]any{}
				}
				if meta["uid"] == nil {
					meta["uid"] = "uid-" + name
				}
				meta["generation"] = c.genSeq
				merged["metadata"] = meta
				if existing, ok := c.objs[k]; ok {
					if st, ok := existing["status"]; ok && merged["status"] == nil {
						merged["status"] = st
					}
				}
				c.objs[k] = merged
				_ = json.NewEncoder(w).Encode(deepCloneMap(merged))
				return
			}

			cur := deepCloneMap(c.objs[k])
			if cur == nil {
				cur = map[string]any{}
			}
			deepMergePatch(cur, patchMap)
			c.genSeq++
			c.objs[k] = cur
			_ = json.NewEncoder(w).Encode(deepCloneMap(cur))
		}
	})
}

func parseK8sPath(p string) (res, ns, name string) {
	trimmed := strings.Trim(p, "/")
	parts := strings.Split(trimmed, "/")
	// /api/v1/namespaces/{ns}/{res}[/{name}] or /apis/{g}/{v}/namespaces/{ns}/{res}[/{name}]
	for i := range parts {
		if parts[i] == "namespaces" && i+2 < len(parts) {
			ns = parts[i+1]
			res = parts[i+2]
			if i+3 < len(parts) {
				name = parts[i+3]
			}
			return res, ns, name
		}
	}
	if len(parts) >= 3 && parts[0] == "api" {
		res = parts[2]
		if len(parts) >= 4 {
			name = parts[3]
		}
	} else if len(parts) >= 4 && parts[0] == "apis" {
		res = parts[3]
		if len(parts) >= 5 {
			name = parts[4]
		}
	}
	return res, "", name
}

func deepCloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func deepMergeMap(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMergeMap(dm, sm)
				continue
			}
			cp := map[string]any{}
			deepMergeMap(cp, sm)
			dst[k] = cp
			continue
		}
		dst[k] = v
	}
}

func deepMergePatch(dst, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMergePatch(dm, pm)
				continue
			}
		}
		dst[k] = v
	}
}

type fakeDiscWithOpenAPI struct {
	*fakedisc.FakeDiscovery
}

func (*fakeDiscWithOpenAPI) OpenAPIV3() openapi.Client { return nil }

func (f *fakeDiscWithOpenAPI) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return f.Resources, nil
}

func fullDiscovery(full bool) discovery.DiscoveryInterface {
	fd := &fakedisc.FakeDiscovery{Fake: &k8stesting.Fake{}}
	resources := []*metav1.APIResourceList{
		{
			GroupVersion: "v1",
			APIResources: []metav1.APIResource{
				{Name: "namespaces", Kind: "Namespace", Namespaced: false, Verbs: metav1.Verbs{"get", "list"}},
				{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
				{Name: "persistentvolumeclaims", Kind: "PersistentVolumeClaim", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
			},
		},
	}
	if full {
		resources = append(resources,
			&metav1.APIResourceList{
				GroupVersion: "workspace.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "instancetypes", Kind: "InstanceType", Namespaced: false, Verbs: metav1.Verbs{"get", "list"}},
					{Name: "workspaces", Kind: "Workspace", Namespaced: false, Verbs: metav1.Verbs{"get", "list"}},
				},
			},
			&metav1.APIResourceList{
				GroupVersion: "devbox.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "devboxes", Kind: "DevBox", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
				},
			},
			&metav1.APIResourceList{
				GroupVersion: "sshgw.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "sshroutes", Kind: "SSHRoute", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
					{Name: "sshgateways", Kind: "SSHGateway", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
				},
			},
			&metav1.APIResourceList{
				GroupVersion: "fileserver.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "fileservers", Kind: "FileServer", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
				},
			},
			&metav1.APIResourceList{
				GroupVersion: "infer.scclabs.dev/v1alpha1",
				APIResources: []metav1.APIResource{
					{Name: "inferenceservices", Kind: "InferenceService", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
					{Name: "modelroutes", Kind: "ModelRoute", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
					{Name: "tokenratelimitpolicies", Kind: "TokenRateLimitPolicy", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
					{Name: "lorabindings", Kind: "LoRABinding", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "patch", "delete"}},
				},
			},
		)
	}
	fd.Resources = resources
	return &fakeDiscWithOpenAPI{FakeDiscovery: fd}
}

func startGateway(t *testing.T, k8sURL string, fullDisc bool) (*apiserver.Server, http.Handler) {
	t.Helper()
	keysDoc := map[string]any{
		"anonymous": false,
		"keys": []map[string]any{
			{"user": "admin", "namespaces": []string{"*"}, "hash": identity.HashToken(intAdminSecret)},
			{"user": "dev", "namespaces": []string{"team-a"}, "hash": identity.HashToken(intTenantSecret)},
		},
	}
	raw, _ := json.Marshal(keysDoc)
	kf := filepath.Join(t.TempDir(), "keys.yaml")
	if err := os.WriteFile(kf, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cat := kinds.NewCatalog()
	srv, err := apiserver.New(apiserver.Config{
		ClusterName:    "int-cluster",
		LocalConfig:    &rest.Config{Host: k8sURL},
		KeysFile:       kf,
		DisableConsole: true,
		Catalog:        cat,
		Discovery:      fullDiscovery(fullDisc),
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	gw := server.New(srv.Routes(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	return srv, gw.Handler()
}

func callGW(t *testing.T, h http.Handler, method, path, tok string, body any, hdrs ...string) (status int, respHdr http.Header, rawBody []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, rdr)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdrs); i += 2 {
		req.Header.Set(hdrs[i], hdrs[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.Bytes()
}

func TestSixEndToEndCompositionScenarios(t *testing.T) {
	// Scenarios 1, 2, 3, 5, 6 against a full stateful fake cluster.
	k8s := newFakeK8sCluster(true)
	k8sSrv := httptest.NewServer(k8s.handler())
	defer k8sSrv.Close()

	srv1, h1 := startGateway(t, k8sSrv.URL, true)

	// Scenario 6a: the raw passthrough surface is gone for every principal;
	// tenants and administrators alike receive a plain 404.
	for _, secret := range []string{intTenantSecret, intAdminSecret} {
		st, _, rawErr := callGW(t, h1, http.MethodGet, "/v1/raw/namespaces/team-a/pods", secret, nil)
		if st != http.StatusNotFound {
			t.Fatalf("/v1/raw with %q status = %d (%s), want 404", secret, st, string(rawErr))
		}
		var errObj api.Error
		_ = json.Unmarshal(rawErr, &errObj)
		if errObj.Code != api.CodeNotFound {
			t.Fatalf("error code = %q, want NOT_FOUND", errObj.Code)
		}
	}

	// Scenario 2: Volume create -> FileServer/default mount + Scenario 6b cross-instance idempotency.
	st, _, vRaw := callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/volumes", intTenantSecret, domainv1.VolumeCreateRequest{
		Name: "datasets", Size: "20Gi",
	}, "Idempotency-Key", "vol-idem-int")
	if st != http.StatusCreated {
		t.Fatalf("POST /volumes = %d (%s)", st, string(vRaw))
	}

	// Second independent apiserver instance replays exact same Idempotency-Key (200) and rejects mutated body (409).
	_, h2 := startGateway(t, k8sSrv.URL, true)
	st, hdr2, _ := callGW(t, h2, http.MethodPost, "/v1/namespaces/team-a/volumes", intTenantSecret, domainv1.VolumeCreateRequest{
		Name: "datasets", Size: "20Gi",
	}, "Idempotency-Key", "vol-idem-int")
	if st != http.StatusOK || hdr2.Get("X-Idempotency-Replayed") != "true" {
		t.Fatalf("cross-instance replay = %d, header=%v", st, hdr2)
	}
	st, _, cRaw := callGW(t, h2, http.MethodPost, "/v1/namespaces/team-a/volumes", intTenantSecret, domainv1.VolumeCreateRequest{
		Name: "datasets", Size: "50Gi",
	}, "Idempotency-Key", "vol-idem-int")
	if st != http.StatusConflict || !strings.Contains(string(cRaw), api.CodeIdempotencyConflict) {
		t.Fatalf("idempotency conflict = %d (%s)", st, string(cRaw))
	}

	// Removed DevBox fields must fail loudly instead of being silently dropped.
	for _, removed := range []map[string]any{
		{"modelMounts": []map[string]any{{"modelCache": "qwen", "mountPath": "/models/qwen"}}},
		{"preemptible": true},
		{"rootDiskSize": "80Gi"},
		{"rootDiskStorageClass": "block-nvme"},
		{"persistWorkspace": false},
	} {
		body := map[string]any{"name": "legacy-box", "image": "ubuntu:24.04", "instanceType": "gpu-5090-rdma-1x"}
		for k, v := range removed {
			body[k] = v
		}
		st, _, raw := callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/devboxes", intTenantSecret, body)
		if st != http.StatusBadRequest || !strings.Contains(string(raw), "no longer supported") {
			t.Fatalf("removed DevBox field %v = %d (%s)", removed, st, string(raw))
		}
	}

	// Scenario 1: DevBox GPU create -> companion SSHRoute -> RWO delete blocked -> resize to 0-GPU CPU strips GPU fields.
	st, _, dbRaw := callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/devboxes", intTenantSecret, domainv1.DevBoxCreateRequest{
		Name: "pt-dev", Image: "pytorch:25.08", InstanceType: "gpu-5090-rdma-1x",
		Volumes: []domainv1.VolumeMountSpec{{Name: "datasets", MountPath: "/data"}},
		SSH:     &domainv1.DevBoxSSHConfig{Enabled: true, AuthorizedKeys: []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOk4P2hQ5f9e2H7x6vJ5v5y8k4mW8r6Y3t2q1w9e8r7t dev@int"}},
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /devboxes = %d (%s)", st, string(dbRaw))
	}
	var dbView domainv1.DevBoxView
	_ = json.Unmarshal(dbRaw, &dbView)
	if dbView.SSHRouteName != "pt-dev" || !strings.Contains(dbView.SSHCommand, "pt-dev.team-a.svc") {
		t.Fatalf("unexpected SSH view: %+v", dbView)
	}

	// Scenario 2: Mounted volume delete blocked 409 VOLUME_IN_USE.
	st, _, blkRaw := callGW(t, h1, http.MethodDelete, "/v1/namespaces/team-a/volumes/datasets", intTenantSecret, nil)
	if st != http.StatusConflict || !strings.Contains(string(blkRaw), api.CodeVolumeInUse) {
		t.Fatalf("expected 409 VOLUME_IN_USE, got %d (%s)", st, string(blkRaw))
	}

	// Resize DevBox GPU -> CPU and verify GPU fields & nodeSelector stripped cleanly by split-SSA.
	st, _, resRaw := callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/devboxes/pt-dev:resize", intTenantSecret, domainv1.DevBoxResizeRequest{
		InstanceType: "cpu-2c7g",
	})
	if st != http.StatusOK {
		t.Fatalf("POST :resize = %d (%s)", st, string(resRaw))
	}
	k8s.mu.Lock()
	rawDB := maps.Clone(k8s.objs[k8s.key("devboxes", "team-a", "pt-dev")])
	k8s.mu.Unlock()
	specMap, _ := rawDB["spec"].(map[string]any)
	resMap, _ := specMap["resources"].(map[string]any)
	if resMap["gpuModel"] != nil || specMap["nodeSelector"] != nil || specMap["tolerations"] != nil {
		t.Fatalf("expected GPU/scheduling fields stripped on 0-GPU resize, got spec=%+v", specMap)
	}

	// Delete DevBox -> Scenario 3: a transient FileServer write failure must not
	// fail the soft delete (best effort), and the periodic sweep leaves the
	// namespace FileServer to the fileserver operator.
	st, _, _ = callGW(t, h1, http.MethodDelete, "/v1/namespaces/team-a/devboxes/pt-dev", intTenantSecret, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE devbox = %d", st)
	}
	k8s.mu.Lock()
	k8s.failFS = true
	// Seed the pre-handover shape: a gateway-managed FileServer/default whose
	// spec still carries explicit volume mounts.
	k8s.objs[k8s.key("fileservers", "team-a", "default")] = map[string]any{
		"apiVersion": "fileserver.scclabs.dev/v1alpha1",
		"kind":       "FileServer",
		"metadata": map[string]any{
			"name": "default", "namespace": "team-a",
			"labels": map[string]any{"kubeport.scclabs.dev/managed-by": "kp-apiserver"},
		},
		"spec": map[string]any{
			"authMode":     "External",
			"volumeMounts": []any{map[string]any{"name": "datasets", "claimName": "datasets"}},
		},
	}
	k8s.mu.Unlock()
	st, _, _ = callGW(t, h1, http.MethodDelete, "/v1/namespaces/team-a/volumes/datasets", intTenantSecret, nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE /volumes/datasets = %d", st)
	}
	k8s.mu.Lock()
	fsWriteAttempted := !k8s.failFS
	k8s.mu.Unlock()
	if !fsWriteAttempted {
		t.Fatal("expected the trash path to attempt a legacy FileServer mount prune")
	}
	if err := srv1.ReconcileNamespaceOnce(t.Context(), "team-a"); err != nil {
		t.Fatalf("ReconcileNamespaceOnce: %v", err)
	}
	// The failed prune is not retried by the sweep: FileServer convergence is
	// the fileserver operator's job now.
	k8s.mu.Lock()
	fsObj := k8s.objs[k8s.key("fileservers", "team-a", "default")]
	k8s.mu.Unlock()
	fsSpec, _ := fsObj["spec"].(map[string]any)
	if mounts, _ := fsSpec["volumeMounts"].([]any); len(mounts) != 1 {
		t.Fatalf("sweep must not write the FileServer, got %v", mounts)
	}

	// Restore volume -> the next volume write clears the legacy mounts once and
	// the operator auto-discovers the restored RWX claim itself.
	st, _, _ = callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/volumes/datasets:restore", intTenantSecret, nil)
	if st != http.StatusOK {
		t.Fatalf("POST :restore = %d", st)
	}
	k8s.mu.Lock()
	fsAfterRestore := k8s.objs[k8s.key("fileservers", "team-a", "default")]
	k8s.mu.Unlock()
	restoredSpec, _ := fsAfterRestore["spec"].(map[string]any)
	if mounts, found := restoredSpec["volumeMounts"].([]any); found && len(mounts) != 0 {
		t.Fatalf("restore must not remount via the gateway, got %v", mounts)
	}
	if restoredSpec["authMode"] != "External" {
		t.Fatalf("FileServer/default lost its platform spec: %+v", restoredSpec)
	}

	// Scenario 5: native InferenceService fields. POST writes routing/rateLimit/
	// loras onto the CR itself (no companion CRs); PATCH nulling rateLimit prunes
	// just that block and leaves the rest of the spec intact.
	st, _, infRaw := callGW(t, h1, http.MethodPost, "/v1/namespaces/team-a/inferenceservices", intTenantSecret, domainv1.InferenceCreateRequest{
		Name: "qwen", Image: "vllm:latest", InstanceType: "gpu-5090-rdma-1x",
		Route:        &domainv1.InferenceRouteSpec{Enabled: true, ModelName: "qwen-2.5"},
		RateLimit:    &domainv1.InferenceRateLimitSpec{Enabled: true, RequestsPerMinute: 60},
		LoRAAdapters: []domainv1.InferenceLoRASpec{{ArtifactName: "sql-lora", ExposedModelName: "qwen-sql"}},
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /inferenceservices = %d (%s)", st, string(infRaw))
	}
	k8s.mu.Lock()
	_, companionRL := k8s.objs[k8s.key("tokenratelimitpolicies", "team-a", "qwen-ratelimit")]
	_, companionRoute := k8s.objs[k8s.key("modelroutes", "team-a", "qwen")]
	k8s.mu.Unlock()
	if companionRL || companionRoute {
		t.Fatalf("inference companions must not be created: rateLimit=%v route=%v", companionRL, companionRoute)
	}
	st, _, pInf := callGW(t, h1, http.MethodPatch, "/v1/namespaces/team-a/inferenceservices/qwen", intTenantSecret, map[string]any{"rateLimit": nil})
	if st != http.StatusOK || strings.Contains(string(pInf), `"rateLimit":{`) {
		t.Fatalf("PATCH /inferenceservices = %d (%s)", st, string(pInf))
	}
	k8s.mu.Lock()
	infSvc := deepCloneMap(k8s.objs[k8s.key("inferenceservices", "team-a", "qwen")])
	k8s.mu.Unlock()
	infSpec, _ := infSvc["spec"].(map[string]any)
	if _, found := infSpec["rateLimit"]; found {
		t.Fatalf("rateLimit should be pruned from the CR spec: %+v", infSpec)
	}
	if routing, _ := infSpec["routing"].(map[string]any); routing == nil || routing["enabled"] != true {
		t.Fatalf("routing must survive an unrelated PATCH: %+v", infSpec)
	}
	if _, found := infSpec["loras"]; !found {
		t.Fatalf("loras must survive an unrelated PATCH: %+v", infSpec)
	}
	if infSpec["instanceTypeRef"] != "gpu-5090-rdma-1x" {
		t.Fatalf("instanceTypeRef must be passed through by name: %+v", infSpec)
	}

	// Scenario 4: Capability degradation when optional operators are absent.
	minK8s := newFakeK8sCluster(false)
	minSrv := httptest.NewServer(minK8s.handler())
	defer minSrv.Close()
	_, minH := startGateway(t, minSrv.URL, false)

	st, _, capRaw := callGW(t, minH, http.MethodGet, "/v1/capabilities", intTenantSecret, nil)
	if st != http.StatusOK || !strings.Contains(string(capRaw), `"fileSession":false`) || !strings.Contains(string(capRaw), `"volumeTrash":false`) {
		t.Fatalf("unexpected minimal capabilities: %d %s", st, string(capRaw))
	}
	st, _, fsDis := callGW(t, minH, http.MethodPost, "/v1/namespaces/team-a/volumes:file-session", intTenantSecret, map[string]any{})
	if st != http.StatusNotImplemented || !strings.Contains(string(fsDis), api.CodeCapabilityDisabled) {
		t.Fatalf("expected 501 CAPABILITY_DISABLED for file-session, got %d (%s)", st, string(fsDis))
	}
	// When voltrash is disabled, DELETE /volumes/{name} falls back cleanly to physical PVC deletion.
	_, _, _ = callGW(t, minH, http.MethodPost, "/v1/namespaces/team-a/volumes", intTenantSecret, domainv1.VolumeCreateRequest{Name: "tmp", Size: "5Gi"})
	st, _, delRes := callGW(t, minH, http.MethodDelete, "/v1/namespaces/team-a/volumes/tmp", intTenantSecret, nil)
	if st != http.StatusOK || !strings.Contains(string(delRes), `"deleted":true`) {
		t.Fatalf("expected direct physical delete fallback when voltrash disabled, got %d (%s)", st, string(delRes))
	}

	// Without the workspace operator, Workspaces degrade to native Namespace +
	// optional ResourceQuota management under the same domain contract.
	maxPods := 10
	st, _, wsRaw := callGW(t, minH, http.MethodPost, "/v1/workspaces", intAdminSecret, domainv1.WorkspaceCreateRequest{
		Name: "native-ws", DisplayName: "Native Workspace", MaxPods: &maxPods,
	})
	if st != http.StatusCreated {
		t.Fatalf("native workspace create = %d (%s), want 201", st, string(wsRaw))
	}
	if !strings.Contains(string(wsRaw), `"name":"native-ws"`) || !strings.Contains(string(wsRaw), `"namespace":"native-ws"`) {
		t.Fatalf("unexpected native workspace view: %s", string(wsRaw))
	}
	if st, _, _ := callGW(t, minH, http.MethodPost, "/v1/workspaces", intTenantSecret, domainv1.WorkspaceCreateRequest{Name: "tenant-ws"}); st != http.StatusForbidden {
		t.Fatalf("tenant native workspace create = %d, want 403", st)
	}
	st, _, delWS := callGW(t, minH, http.MethodDelete, "/v1/workspaces/native-ws", intAdminSecret, nil)
	if st != http.StatusOK || !strings.Contains(string(delWS), `"deleted":true`) {
		t.Fatalf("native workspace delete = %d (%s), want 200 deleted=true", st, string(delWS))
	}
}
