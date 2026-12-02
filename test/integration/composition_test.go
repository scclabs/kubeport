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
	"github.com/scclabs/kubeport/apiserver/server"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	intAdminSecret  = "kp_sk_integration_admin"
	intTenantSecret = "kp_sk_integration_tenant"
)

type fakeK8sCluster struct {
	mu     sync.Mutex
	objs   map[string]map[string]any // key: resource|ns|name
	uidSeq int
	genSeq int64
}

func newFakeK8sCluster() *fakeK8sCluster {
	c := &fakeK8sCluster{
		objs: map[string]map[string]any{},
	}
	c.seed("namespaces", "", "team-a", map[string]any{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata":   map[string]any{"name": "team-a"},
	})
	c.seed("storageclasses", "", "block-nvme", map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"provisioner": "rbd.csi.ceph.com",
		"parameters":  map[string]any{"clusterID": "secret-internal-id"},
		"metadata": map[string]any{
			"name":        "block-nvme",
			"annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"},
		},
	})
	c.seed("storageclasses", "", "shared-fs", map[string]any{
		"apiVersion":           "storage.k8s.io/v1",
		"kind":                 "StorageClass",
		"provisioner":          "cephfs.csi.ceph.com",
		"allowVolumeExpansion": true,
		"metadata":             map[string]any{"name": "shared-fs"},
	})
	c.seed("nodes", "", "gpu-node-1", map[string]any{
		"apiVersion": "v1",
		"kind":       "Node",
		"metadata":   map[string]any{"name": "gpu-node-1", "labels": map[string]any{"gpu": "5090"}},
		"status": map[string]any{
			"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}},
			"allocatable": map[string]any{"cpu": "64", "memory": "256Gi", "nvidia.com/gpu": "4"},
		},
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
		},
	})
	c.seed("resourcepools", "", "pool-5090", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "pool-5090"},
		"spec": map[string]any{
			"instanceTypes": []any{"gpu-5090-rdma-1x"},
			"nodeSelector":  map[string]any{"gpu": "5090"},
		},
	})
	c.seed("workspaces", "", "team-a", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec":       map[string]any{"displayName": "Team A", "resourcePools": []any{"pool-5090"}},
		"status":     map[string]any{"namespace": "team-a", "phase": "Running"},
	})
	c.seed("configmaps", "kubeport-system", "workspace-platform", map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "workspace-platform", "namespace": "kubeport-system"},
		"data":       map[string]any{"config.yaml": "trashRetention: 24h\nstorage:\n  defaultStorageClass: block-nvme\n  sharedVolume:\n    storageClassName: shared-fs\n"},
	})
	c.seed("fileservers", "team-a", "default", map[string]any{
		"apiVersion": "fileserver.scclabs.dev/v1alpha1",
		"kind":       "FileServer",
		"metadata":   map[string]any{"name": "default", "namespace": "team-a"},
		"spec":       map[string]any{"authMode": "External"},
		"status":     map[string]any{"phase": "Running", "url": "https://fs.example.com/team-a"},
	})
	c.seed("persistentvolumeclaims", "team-a", "datasets", map[string]any{
		"apiVersion": "v1",
		"kind":       "PersistentVolumeClaim",
		"metadata":   map[string]any{"name": "datasets", "namespace": "team-a"},
		"spec": map[string]any{
			"accessModes":      []any{"ReadWriteMany"},
			"storageClassName": "shared-fs",
			"resources":        map[string]any{"requests": map[string]any{"storage": "100Gi"}},
		},
		"status": map[string]any{"phase": "Bound"},
	})
	c.seed("resourceusages", "team-a", "u-1", map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "ResourceUsage",
		"metadata":   map[string]any{"name": "u-1", "namespace": "team-a"},
		"spec": map[string]any{
			"workloadName": "pt-dev",
			"workloadKind": "DevBox",
			"windowStart":  "2026-12-01T00:00:00Z",
			"windowEnd":    "2026-12-01T01:00:00Z",
			"resources":    map[string]any{"cpu": "4", "memory": "16Gi", "gpu": "1"},
		},
	})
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
			if name != "" {
				obj, ok := c.objs[c.key(res, ns, name)]
				if !ok {
					writeK8sNotFound(w, res, name)
					return
				}
				_ = json.NewEncoder(w).Encode(obj)
				return
			}
			var items []any
			for k, obj := range c.objs {
				parts := strings.SplitN(k, "|", 3)
				if parts[0] != res {
					continue
				}
				if ns != "" && parts[1] != ns {
					continue
				}
				items = append(items, obj)
			}
			if items == nil {
				items = []any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})

		case http.MethodPost:
			raw, _ := io.ReadAll(r.Body)
			obj := decodePayload(raw)
			meta, _ := obj["metadata"].(map[string]any)
			if meta == nil {
				meta = map[string]any{}
				obj["metadata"] = meta
			}
			n, _ := meta["name"].(string)
			if n == "" {
				n = name
			}
			if ns != "" {
				meta["namespace"] = ns
			}
			c.genSeq++
			meta["generation"] = c.genSeq
			c.objs[c.key(res, ns, n)] = obj
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(obj)

		case http.MethodPatch, http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			patchObj := decodePayload(raw)
			k := c.key(res, ns, name)
			existing, ok := c.objs[k]
			if !ok {
				if r.Method == http.MethodPatch && strings.Contains(r.Header.Get("Content-Type"), "apply-patch") {
					existing = map[string]any{}
				} else {
					writeK8sNotFound(w, res, name)
					return
				}
			}
			merged := deepMerge(cloneMap(existing), patchObj)
			meta, _ := merged["metadata"].(map[string]any)
			if meta == nil {
				meta = map[string]any{}
				merged["metadata"] = meta
			}
			meta["name"] = name
			if ns != "" {
				meta["namespace"] = ns
			}
			c.objs[k] = merged
			_ = json.NewEncoder(w).Encode(merged)

		case http.MethodDelete:
			k := c.key(res, ns, name)
			if _, ok := c.objs[k]; !ok {
				writeK8sNotFound(w, res, name)
				return
			}
			delete(c.objs, k)
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "status": "Success"})
		}
	})
}

func parseK8sPath(path string) (res, ns, name string) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) >= 2 && segs[0] == "api" && segs[1] == "v1" {
		segs = segs[2:]
	} else if len(segs) >= 3 && segs[0] == "apis" {
		segs = segs[3:]
	}
	if len(segs) >= 2 && segs[0] == "namespaces" {
		ns = segs[1]
		segs = segs[2:]
	}
	if len(segs) >= 1 {
		res = segs[0]
	}
	if len(segs) >= 2 {
		name = segs[1]
	}
	return res, ns, name
}

func writeK8sNotFound(w http.ResponseWriter, res, name string) {
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind": "Status", "apiVersion": "v1", "status": "Failure",
		"reason": "NotFound", "code": 404, "message": res + " " + name + " not found",
	})
}

func decodePayload(raw []byte) map[string]any {
	out := map[string]any{}
	if j, err := yaml.YAMLToJSON(raw); err == nil {
		_ = json.Unmarshal(j, &out)
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		return map[string]any{}
	}
	return out
}

func deepMerge(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = map[string]any{}
	}
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		sm, sOK := v.(map[string]any)
		dm, dOK := dst[k].(map[string]any)
		if sOK && dOK {
			dst[k] = deepMerge(dm, sm)
			continue
		}
		dst[k] = v
	}
	return dst
}

type fakeDiscoveryWithOpenAPI struct {
	*fakedisc.FakeDiscovery
}

func (f *fakeDiscoveryWithOpenAPI) OpenAPIV3() openapi.Client { return nil }
func (f *fakeDiscoveryWithOpenAPI) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return f.Resources, nil
}

func newFullDiscovery() discovery.DiscoveryInterface {
	verbs := metav1.Verbs{"get", "list"}
	fd := &fakedisc.FakeDiscovery{Fake: &k8stesting.Fake{}}
	fd.Resources = []*metav1.APIResourceList{
		{GroupVersion: "workspace.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "workspaces", Kind: "Workspace", Namespaced: false, Verbs: verbs},
			{Name: "instancetypes", Kind: "InstanceType", Namespaced: false, Verbs: verbs},
			{Name: "resourcepools", Kind: "ResourcePool", Namespaced: false, Verbs: verbs},
		}},
		{GroupVersion: "datadock.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "clusterdatasets", Kind: "ClusterDataset", Namespaced: false, Verbs: verbs},
			{Name: "clusterdatasetpools", Kind: "ClusterDatasetPool", Namespaced: false, Verbs: verbs},
		}},
		{GroupVersion: "devbox.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "devboxes", Kind: "DevBox", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "fileserver.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "fileservers", Kind: "FileServer", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "imgbuild.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "imagebuilds", Kind: "ImageBuild", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "metering.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "resourceusages", Kind: "ResourceUsage", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "trainjob.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "traintasks", Kind: "TrainTask", Namespaced: true, Verbs: verbs},
			{Name: "traintaskgroups", Kind: "TrainTaskGroup", Namespaced: true, Verbs: verbs},
			{Name: "benchmarksuites", Kind: "BenchmarkSuite", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "infer.scclabs.dev/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "inferenceservices", Kind: "InferenceService", Namespaced: true, Verbs: verbs},
		}},
	}
	return &fakeDiscoveryWithOpenAPI{FakeDiscovery: fd}
}

func startGateway(t *testing.T, cluster *fakeK8sCluster, disc discovery.DiscoveryInterface) *httptest.Server {
	t.Helper()
	k8sSrv := httptest.NewServer(cluster.handler())
	t.Cleanup(k8sSrv.Close)

	keysPath := filepath.Join(t.TempDir(), "keys.yaml")
	keysYAML := "keys:\n" +
		"  - user: admin\n    keyID: admin\n    namespaces: [\"*\"]\n    hash: " + identity.HashToken(intAdminSecret) + "\n" +
		"  - user: alice\n    keyID: tenant\n    hash: " + identity.HashToken(intTenantSecret) + "\n    namespaces:\n      - team-a\n"
	if err := os.WriteFile(keysPath, []byte(keysYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := apiserver.New(apiserver.Config{
		ClusterName: "gpu-int-1",
		LocalConfig: &rest.Config{Host: k8sSrv.URL},
		KeysFile:    keysPath,
		Catalog:     kinds.NewCatalog(),
		Discovery:   disc,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("apiserver.New: %v", err)
	}
	gw := httptest.NewServer(server.New(s.Routes(), s.Log()).Handler())
	t.Cleanup(gw.Close)
	return gw
}

func doJSON(t *testing.T, srv *httptest.Server, method, path, secret string, body any, headers map[string]string) (status int, out []byte) {
	t.Helper()
	var r io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestThinManagementGatewayEndToEnd(t *testing.T) {
	cluster := newFakeK8sCluster()
	gw := startGateway(t, cluster, newFullDiscovery())

	// 1. Capabilities reports all discovered operator modules including datadock.
	code, body := doJSON(t, gw, http.MethodGet, "/v1/capabilities", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/capabilities = %d (%s)", code, body)
	}
	var caps domainv1.CapabilitiesResponse
	if err := json.Unmarshal(body, &caps); err != nil {
		t.Fatal(err)
	}
	if !caps.Modules["datadock"] || !caps.Features["datasets"] || !caps.Modules["devbox"] {
		t.Fatalf("unexpected capabilities: modules=%+v features=%+v", caps.Modules, caps.Features)
	}

	// 2. Sanitized StorageClasses omits CSI parameters.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/storageclasses", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET storageclasses = %d (%s)", code, body)
	}
	if strings.Contains(string(body), "secret-internal-id") {
		t.Fatalf("storageclasses leaked CSI parameter: %s", body)
	}

	// 3. InstanceTypes computes live GPU slot availability; ?raw=true returns native CR for admin.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/instancetypes/gpu-5090-rdma-1x", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET instancetype = %d (%s)", code, body)
	}
	var it domainv1.InstanceTypeView
	_ = json.Unmarshal(body, &it)
	if it.SchedulableCount != 4 {
		t.Fatalf("schedulableCount = %d, want 4", it.SchedulableCount)
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/instancetypes/gpu-5090-rdma-1x?raw=true", intAdminSecret, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"kind":"InstanceType"`) {
		t.Fatalf("GET instancetype ?raw=true = %d (%s)", code, body)
	}
	code, _ = doJSON(t, gw, http.MethodGet, "/v1/instancetypes/gpu-5090-rdma-1x?raw=true", intTenantSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("tenant GET instancetype ?raw=true = %d, want 403", code)
	}

	// 3b. Overview: tenants see their own Workspace but not the cluster-wide
	// namespace count; cluster admins see both.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/overview?namespace=team-a", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("tenant GET /v1/overview = %d (%s)", code, body)
	}
	var ov map[string]any
	_ = json.Unmarshal(body, &ov)
	if _, leaked := ov["namespaces"]; leaked {
		t.Fatalf("tenant overview leaks the cluster namespace count: %s", body)
	}
	ws, _ := ov["workspace"].(map[string]any)
	if ws == nil || ws["name"] != "team-a" || ws["spec"] == nil {
		t.Fatalf("tenant overview missing own workspace summary: %s", body)
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/overview", intTenantSecret, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"workspace":{`) {
		t.Fatalf("tenant GET namespace overview = %d (%s)", code, body)
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/overview", intAdminSecret, nil, nil)
	ov = nil
	_ = json.Unmarshal(body, &ov)
	if code != http.StatusOK || ov["namespaces"] == nil {
		t.Fatalf("admin overview must report namespaces: %d (%s)", code, body)
	}

	// 4. Concise zero-translation CRD CRUD on /v1/namespaces/{ns}/devboxes (omitting apiVersion/kind auto-fills GVK).
	code, body = doJSON(t, gw, http.MethodPost, "/v1/namespaces/team-a/devboxes", intTenantSecret, map[string]any{
		"metadata": map[string]any{"name": "pt-dev"},
		"spec":     map[string]any{"image": "ubuntu:24.04", "instanceTypeRef": "gpu-5090-rdma-1x"},
	}, nil)
	if code != http.StatusCreated || !strings.Contains(string(body), `"kind":"DevBox"`) {
		t.Fatalf("POST /v1/namespaces/team-a/devboxes = %d (%s)", code, body)
	}
	// Missing item returns unified kubeport NOT_FOUND error envelope (not raw K8s Status).
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/devboxes/no-such-box", intTenantSecret, nil, nil)
	if code != http.StatusNotFound || !strings.Contains(string(body), `"code":"NOT_FOUND"`) {
		t.Fatalf("GET missing devbox = %d (%s), want 404 NOT_FOUND envelope", code, body)
	}
	// Partial PATCH via admin on concise route preserves alice's created-by annotation.
	code, body = doJSON(t, gw, http.MethodPatch, "/v1/namespaces/team-a/devboxes/pt-dev", intAdminSecret, map[string]any{
		"spec": map[string]any{"desiredState": "Stopped"},
	}, map[string]string{"Content-Type": "application/merge-patch+json"})
	if code != http.StatusOK {
		t.Fatalf("PATCH /v1/namespaces/team-a/devboxes/pt-dev = %d (%s)", code, body)
	}
	var patched map[string]any
	_ = json.Unmarshal(body, &patched)
	ann, _ := patched["metadata"].(map[string]any)["annotations"].(map[string]any)
	if got := ann[wellknown.AnnotationCreatedBy]; got != "alice@tenant" {
		t.Fatalf("created-by after partial patch = %v, want alice@tenant", got)
	}

	// Cluster-admin cross-namespace list succeeds; scoped tenant is rejected with 403.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/devboxes", intAdminSecret, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), "pt-dev") {
		t.Fatalf("admin cross-ns GET /v1/devboxes = %d (%s)", code, body)
	}
	code, _ = doJSON(t, gw, http.MethodGet, "/v1/devboxes", intTenantSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("tenant cross-ns GET /v1/devboxes = %d, want 403", code)
	}

	// Cluster-scoped Workspace CRD via concise /v1/workspaces (admin-only).
	code, body = doJSON(t, gw, http.MethodPost, "/v1/workspaces", intAdminSecret, map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec":       map[string]any{"displayName": "Team A"},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("admin POST /v1/workspaces = %d (%s)", code, body)
	}
	code, _ = doJSON(t, gw, http.MethodGet, "/v1/workspaces", intTenantSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("tenant GET /v1/workspaces = %d, want 403", code)
	}

	// Raw /v1/k8s/... path alias reads the exact same DevBox object.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/pt-dev", intTenantSecret, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"Stopped"`) {
		t.Fatalf("GET /v1/k8s devbox = %d (%s)", code, body)
	}

	// 5. Diagnose works on the natively created DevBox and on PVCs (both aliases).
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/devboxes/pt-dev:diagnose", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET devbox:diagnose = %d (%s)", code, body)
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/volumes/datasets:diagnose", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET volume:diagnose = %d (%s)", code, body)
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/persistentvolumeclaims/datasets:diagnose", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET persistentvolumeclaims:diagnose = %d (%s)", code, body)
	}

	// 6. OpenAPI 3.1 publishes full CRD schemas by default and filters with ?installed=true.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/openapi.json", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json = %d", code)
	}
	var oaFull map[string]any
	_ = json.Unmarshal(body, &oaFull)
	oaPaths := oaFull["paths"].(map[string]any)
	if _, ok := oaPaths["/v1/namespaces/{namespace}/modelrepositories"]; !ok {
		t.Fatal("default OpenAPI must include all pinned CRDs (including modelrepositories)")
	}
	code, body = doJSON(t, gw, http.MethodGet, "/v1/openapi.json?installed=true", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json?installed=true = %d", code)
	}
	var oaInstalled map[string]any
	_ = json.Unmarshal(body, &oaInstalled)
	oaInstPaths := oaInstalled["paths"].(map[string]any)
	if _, ok := oaInstPaths["/v1/namespaces/{namespace}/devboxes"]; !ok {
		t.Fatal("installed OpenAPI missing discovered devboxes")
	}
	if _, ok := oaInstPaths["/v1/namespaces/{namespace}/modelrepositories"]; ok {
		t.Fatal("installed OpenAPI should omit undiscovered modelrepositories")
	}

	// 7. FileServer STS session wakes existing FileServer/default and mints a JWT.
	code, body = doJSON(t, gw, http.MethodPost, "/v1/namespaces/team-a/volumes:file-session", intTenantSecret, map[string]any{"scope": "files:rw"}, nil)
	if code != http.StatusOK {
		t.Fatalf("POST volumes:file-session = %d (%s)", code, body)
	}
	var sess domainv1.FileSessionResponse
	_ = json.Unmarshal(body, &sess)
	if sess.AccessToken == "" || sess.URL != "https://fs.example.com/team-a" {
		t.Fatalf("unexpected file session: %+v", sess)
	}

	// 8. Usage aggregation returns metering totals.
	code, body = doJSON(t, gw, http.MethodGet, "/v1/namespaces/team-a/usage", intTenantSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET usage = %d (%s)", code, body)
	}
	var usage domainv1.UsageQueryResponse
	_ = json.Unmarshal(body, &usage)
	if usage.RecordCount != 1 {
		t.Fatalf("usage recordCount = %d, want 1", usage.RecordCount)
	}

	// 9. Legacy translated DTO and primitive routes remain permanently removed (404).
	for _, retired := range []string{
		"/v1/raw",
		"/v1/apply",
		"/v1/kinds",
		"/v1/namespaces/team-a/volumes",
		"/v1/namespaces/team-a/models",
	} {
		code, _ = doJSON(t, gw, http.MethodGet, retired, intAdminSecret, nil, nil)
		if code != http.StatusNotFound {
			t.Errorf("retired GET %s = %d, want 404", retired, code)
		}
	}

	// 10. Sensitive resources stay permanently blocked on both concise and raw paths.
	for _, blocked := range []string{
		"/v1/k8s/api/v1/namespaces/team-a/secrets",
		"/v1/k8s/api/v1/namespaces/team-a/pods",
		"/v1/k8s/api/v1/nodes",
	} {
		code, _ = doJSON(t, gw, http.MethodGet, blocked, intAdminSecret, nil, nil)
		if code != http.StatusForbidden {
			t.Errorf("sensitive GET %s = %d, want 403", blocked, code)
		}
	}
	for _, unmounted := range []string{
		"/v1/namespaces/team-a/secrets",
		"/v1/namespaces/team-a/pods",
		"/v1/nodes",
	} {
		code, _ = doJSON(t, gw, http.MethodGet, unmounted, intAdminSecret, nil, nil)
		if code != http.StatusNotFound {
			t.Errorf("sensitive concise GET %s = %d, want 404", unmounted, code)
		}
	}
}
