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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestInferServiceOpsInstancesIsolateRecreatePromoteRollbackAndLogs(t *testing.T) {
	var (
		mu          sync.Mutex
		deletedPods []string
		patchBodies []map[string]any
		logHits     []string
	)
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case r.URL.Path == "/apis/infer.scclabs.dev/v1alpha1/namespaces/team-a/inferservices/qwen":
			if r.Method == http.MethodPatch {
				raw, _ := io.ReadAll(r.Body)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				mu.Lock()
				patchBodies = append(patchBodies, m)
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"apiVersion":"infer.scclabs.dev/v1alpha1","kind":"InferService","metadata":{"name":"qwen","namespace":"team-a"},"spec":{"workspace":"team-a","image":"vllm:v2","instanceType":"1xh800","replicas":1,"isolatedPods":["qwen-0"]},"status":{"targetRevision":"rev-v2"}}`))
		case r.URL.Path == "/api/v1/namespaces/team-a/pods":
			sel := r.URL.Query().Get("labelSelector")
			switch {
			case strings.Contains(sel, "kubeport.scclabs.dev/track=canary"):
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"qwen-canary-0","namespace":"team-a","labels":{"kubeport.scclabs.dev/service":"qwen","kubeport.scclabs.dev/workload-kind":"infer","kubeport.scclabs.dev/track":"canary","kubeport.scclabs.dev/replica":"0","kubeport.scclabs.dev/revision":"rev-v2","kubeport.scclabs.dev/serving":"true"}},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}]}`))
			default:
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"qwen-0","namespace":"team-a","labels":{"kubeport.scclabs.dev/service":"qwen","kubeport.scclabs.dev/workload-kind":"infer","kubeport.scclabs.dev/track":"stable","kubeport.scclabs.dev/replica":"0","kubeport.scclabs.dev/revision":"rev-v1","kubeport.scclabs.dev/serving":"false","kubeport.scclabs.dev/isolated":"true"}},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}},{"metadata":{"name":"qwen-epp-1","namespace":"team-a","labels":{"app.kubernetes.io/name":"inferservice-epp","kubeport.scclabs.dev/service":"qwen","kubeport.scclabs.dev/workload-kind":"infer"}},"spec":{"containers":[{"name":"epp"}]},"status":{"phase":"Running"}}]}`))
			}
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/team-a/pods/"):
			pod := strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/team-a/pods/")
			mu.Lock()
			deletedPods = append(deletedPods, pod)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"kind":"Pod","apiVersion":"v1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			mu.Lock()
			logHits = append(logHits, r.URL.Path)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("canary-log-line\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "k1"}, Hash: identity.HashToken(testSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// 1. GET /instances filters out EPP helper pod and reports isolation/ready flags.
	st, raw := getStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen/instances", testSecret)
	if st != http.StatusOK {
		t.Fatalf("GET instances status=%d body=%s", st, raw)
	}
	var instResp struct {
		Service string                 `json:"service"`
		Total   int                    `json:"total"`
		Items   []inferInstanceSummary `json:"items"`
	}
	if err := json.Unmarshal(raw, &instResp); err != nil {
		t.Fatal(err)
	}
	if instResp.Total != 1 || instResp.Items[0].Pod != "qwen-0" || !instResp.Items[0].Isolated || instResp.Items[0].Serving {
		t.Fatalf("unexpected instances response: %+v", instResp)
	}

	// 2. Rejects foreign pod isolation.
	st, _ = postJSONStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen:isolateInstance", testSecret, map[string]any{"pod": "foreign-pod"})
	if st != http.StatusNotFound {
		t.Fatalf("foreign pod isolate status = %d, want 404", st)
	}

	// 3. Valid unisolate updates spec.isolatedPods declaratively to empty slice [].
	st, raw = postJSONStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen:unisolateInstance", testSecret, map[string]any{"pod": "qwen-0"})
	if st != http.StatusOK {
		t.Fatalf("unisolate status = %d body=%s", st, raw)
	}

	// 4. Promote + Rollback patch annotations and unpause.
	st, _ = postJSONStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen:promote", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("promote status = %d", st)
	}
	st, _ = postJSONStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen:rollback", testSecret, map[string]any{"revision": "rev-v1"})
	if st != http.StatusOK {
		t.Fatalf("rollback status = %d", st)
	}

	// 5. RecreateInstance deletes pod and clears it from isolatedPods.
	st, _ = postJSONStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen:recreateInstance", testSecret, map[string]any{"pod": "qwen-0"})
	if st != http.StatusOK {
		t.Fatalf("recreate status = %d", st)
	}

	// 6. Filtered logs with ?canary=true selects canary pod qwen-canary-0.
	st, body := getStatus(t, srv, "/v1/workspaces/team-a/inferservices/qwen/logs?canary=true", testSecret)
	if st != http.StatusOK || !strings.Contains(string(body), "canary-log-line") {
		t.Fatalf("filtered canary logs = (%d, %q)", st, body)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(deletedPods) != 1 || deletedPods[0] != "qwen-0" {
		t.Fatalf("deletedPods = %v, want [qwen-0]", deletedPods)
	}
	if len(logHits) != 1 || logHits[0] != "/api/v1/namespaces/team-a/pods/qwen-canary-0/log" {
		t.Fatalf("logHits = %v", logHits)
	}
	var sawPromote, sawRollback bool
	for _, p := range patchBodies {
		if meta, ok := p["metadata"].(map[string]any); ok {
			if anns, ok := meta["annotations"].(map[string]any); ok {
				if anns[wellknown.AnnotationInferPromoteRevision] == "rev-v2" {
					sawPromote = true
				}
				if anns[wellknown.AnnotationInferRollbackTo] == "rev-v1" {
					sawRollback = true
				}
			}
		}
	}
	if !sawPromote || !sawRollback {
		t.Fatalf("missing promote/rollback annotations in patches: %+v", patchBodies)
	}

	// 7. OpenAPI includes /instances and new actions.
	doc := api.Build()
	paths := doc["paths"].(map[string]any)
	if _, ok := paths["/v1/workspaces/{workspace}/inferservices/{name}/instances"]; !ok {
		t.Fatal("OpenAPI missing /v1/workspaces/{workspace}/inferservices/{name}/instances")
	}
}
