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
	"testing"

	"github.com/scclabs/kubeport/apis/wellknown"
)

type translateCapture struct {
	created map[string]any
	patched map[string]any
}

func newTranslateMockCluster(t *testing.T, capture *translateCapture) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/workspaces/team-a":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"team-a"},"spec":{}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/resourcepools/gpu-pool":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"gpu-pool"},"spec":{"nodeSelector":{"pool":"gpu"},"billingMode":"spot"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/resourcepools/reserved-other":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"ResourcePool","metadata":{"name":"reserved-other"},"spec":{"reservedForWorkspaces":["team-b"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/h800-1x":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceType","metadata":{"name":"h800-1x"},"spec":{"cpu":8,"memory":"64Gi","gpu":1,"gpuType":"H800","systemDiskGiB":200,"rdma":true,"nodeSelector":{"gpu":"h800"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/cpu-2c4g":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceType","metadata":{"name":"cpu-2c4g"},"spec":{"cpu":2,"memory":"4Gi"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/storage.scclabs.dev/v1alpha1/sharedvolumes/team-fs":
			_, _ = w.Write([]byte(`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"SharedVolume","metadata":{"name":"team-fs"},"spec":{"subPathTemplate":"{workspace}","mountPath":"/mnt/shared","allowedWorkspaces":["team-a"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/storage.scclabs.dev/v1alpha1/publicdata/imagenet":
			_, _ = w.Write([]byte(`{"apiVersion":"storage.scclabs.dev/v1alpha1","kind":"PublicData","metadata":{"name":"imagenet"},"spec":{"kind":"hf-dataset","source":"hf://imagenet","mountPath":"/mnt/public/imagenet"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box-1":
			_, _ = w.Write([]byte(`{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box-1","namespace":"team-a","labels":{"` + wellknown.LabelWorkspace + `":"team-a","` + wellknown.LabelResourcePool + `":"gpu-pool"}},"spec":{"image":"pytorch:2.4"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			raw, _ := io.ReadAll(r.Body)
			if capture != nil {
				_ = json.Unmarshal(raw, &capture.created)
			}
			_, _ = w.Write(raw)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box-1":
			raw, _ := io.ReadAll(r.Body)
			var patchDoc map[string]any
			_ = json.Unmarshal(raw, &patchDoc)
			if capture != nil {
				capture.patched = patchDoc
			}
			respDoc := map[string]any{
				"apiVersion": "devbox.scclabs.dev/v1alpha1",
				"kind":       "DevBox",
				"metadata": map[string]any{
					"name":      "box-1",
					"namespace": "team-a",
				},
			}
			if m, ok := patchDoc["metadata"].(map[string]any); ok {
				if lbls, ok := m["labels"]; ok {
					respDoc["metadata"].(map[string]any)["labels"] = lbls
				}
			}
			if sp, ok := patchDoc["spec"]; ok {
				respDoc["spec"] = sp
			}
			_ = json.NewEncoder(w).Encode(respDoc)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func postAuthedJSON(t *testing.T, srv *httptest.Server, path, body string) (status int, respBody string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+westSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestDevBoxPlatformTranslationOnCreate(t *testing.T) {
	capture := &translateCapture{}
	k8sSrv := newTranslateMockCluster(t, capture)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	code, respBody := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes", `{
		"name": "box-1",
		"image": "pytorch/pytorch:2.4.0",
		"resourcePool": "gpu-pool",
		"instanceType": "h800-1x",
		"queue": "team-a-q",
		"sshPublicKeys": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA test@host"],
		"volumes": [
			{"kind": "sharedVolume", "name": "team-fs"},
			{"kind": "publicData", "name": "imagenet"},
			{"kind": "pvc", "claimName": "custom-pvc", "mountPath": "/data", "readOnly": true}
		]
	}`)
	if code != http.StatusCreated {
		t.Fatalf("create devbox = %d (%s), want 201", code, respBody)
	}

	meta, _ := capture.created["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	if labels[wellknown.LabelWorkspace] != "team-a" ||
		labels[wellknown.LabelResourcePool] != "gpu-pool" ||
		labels[wellknown.LabelInstanceType] != "h800-1x" ||
		labels[wellknown.LabelBillingMode] != "spot" ||
		labels[wellknown.LabelKueueQueueName] != "team-a-q" {
		t.Fatalf("unexpected translated metadata.labels: %+v", labels)
	}

	spec, _ := capture.created["spec"].(map[string]any)
	for _, legacyKey := range []string{"workspace", "resourcePool", "instanceType", "queue", "sshPublicKeys"} {
		if _, exists := spec[legacyKey]; exists {
			t.Errorf("platform key %q should be stripped from compiled DevBoxSpec", legacyKey)
		}
	}
	res, _ := spec["resources"].(map[string]any)
	if res["cpu"] != "8" || res["memory"] != "64Gi" || res["gpu"] != float64(1) {
		t.Fatalf("unexpected compiled resources: %+v", res)
	}
	extra, _ := res["extra"].(map[string]any)
	if extra["rdma/hca"] != "1" {
		t.Fatalf("expected rdma/hca=1, got %+v", extra)
	}
	rd, _ := spec["rootDisk"].(map[string]any)
	if rd["sizeGiB"] != float64(200) {
		t.Fatalf("expected rootDisk.sizeGiB=200 from instanceType, got %+v", rd)
	}
	sshMap, _ := spec["ssh"].(map[string]any)
	if sshMap["authorizedKeysSecretRef"] != wellknown.DevBoxAuthorizedKeysSecret {
		t.Fatalf("expected default authorizedKeysSecretRef, got %+v", sshMap)
	}
	sched, _ := spec["scheduling"].(map[string]any)
	if sched["priorityClassName"] != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("expected spot priority %s, got %v", wellknown.PrioritySpotOpportunistic, sched["priorityClassName"])
	}
	vols, _ := spec["volumes"].([]any)
	if len(vols) != 3 {
		t.Fatalf("expected 3 translated PVC volumes, got %d (%+v)", len(vols), vols)
	}
	v0, _ := vols[0].(map[string]any)
	if v0["claimName"] != "kp-sharedvolume-team-fs" || v0["subPath"] != "team-a" || v0["mountPath"] != "/mnt/shared" {
		t.Fatalf("unexpected translated sharedVolume: %+v", v0)
	}
	v1, _ := vols[1].(map[string]any)
	if v1["claimName"] != "kp-publicdata-imagenet" || v1["readOnly"] != true || v1["mountPath"] != "/mnt/public/imagenet" {
		t.Fatalf("unexpected translated publicData: %+v", v1)
	}
}

func TestDevBoxTranslationRejectsRemovedFieldsAndRestrictedPool(t *testing.T) {
	k8sSrv := newTranslateMockCluster(t, nil)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	cases := []struct {
		name     string
		body     string
		wantCode int
	}{
		{
			name:     "enableContainerBuild rejected",
			body:     `{"name":"b1","image":"ubuntu:24.04","enableContainerBuild":true}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "objectMount volume rejected",
			body:     `{"name":"b2","image":"ubuntu:24.04","volumes":[{"kind":"objectMount","name":"bucket"}]}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "cloudDisk volume rejected",
			body:     `{"name":"b3","image":"ubuntu:24.04","volumes":[{"kind":"cloudDisk","name":"disk-1"}]}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "reserved pool rejected",
			body:     `{"name":"b4","image":"ubuntu:24.04","resourcePool":"reserved-other","instanceType":"cpu-2c4g"}`,
			wantCode: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, respBody := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes", tc.body)
			if code != tc.wantCode {
				t.Fatalf("%s status = %d (%s), want %d", tc.name, code, respBody, tc.wantCode)
			}
		})
	}
}

func TestDevBoxResizePlatformAndNative(t *testing.T) {
	capture := &translateCapture{}
	k8sSrv := newTranslateMockCluster(t, capture)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// 1. Platform resize keeps existing gpu-pool and switches flavor to cpu-2c4g.
	code, respBody := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes/box-1:resize",
		`{"instanceType":"cpu-2c4g"}`)
	if code != http.StatusOK {
		t.Fatalf("platform resize status = %d (%s), want 200", code, respBody)
	}
	spec, _ := capture.patched["spec"].(map[string]any)
	res, _ := spec["resources"].(map[string]any)
	if res["cpu"] != "2" || res["memory"] != "4Gi" {
		t.Fatalf("unexpected resized resources: %+v", res)
	}
	meta, _ := capture.patched["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	if labels[wellknown.LabelInstanceType] != "cpu-2c4g" || labels[wellknown.LabelResourcePool] != "gpu-pool" {
		t.Fatalf("unexpected resized labels: %+v", labels)
	}

	// 2. Native direct resources resize.
	capture.patched = nil
	code2, respBody2 := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes/box-1:resize",
		`{"resources":{"cpu":"16","memory":"32Gi"}}`)
	if code2 != http.StatusOK {
		t.Fatalf("native resize status = %d (%s), want 200", code2, respBody2)
	}
	spec2, _ := capture.patched["spec"].(map[string]any)
	res2, _ := spec2["resources"].(map[string]any)
	if res2["cpu"] != "16" || res2["memory"] != "32Gi" {
		t.Fatalf("unexpected native resized resources: %+v", res2)
	}
}

func TestDevBoxLogicalQueueTranslationAndSpotRejection(t *testing.T) {
	capture := &translateCapture{}
	baseSrv := newTranslateMockCluster(t, capture)
	// Wrap base mock cluster to also serve a managed "ondemand" Queue in team-a.
	srvMux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/namespaces/team-a/queues/ondemand" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Queue","metadata":{"name":"ondemand","namespace":"team-a"},"spec":{"workspace":"team-a","queueClass":"OnDemand"}}`))
			return
		}
		http.DefaultServeMux.ServeHTTP(w, r)
	}))
	srvMux.Close()

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveWorkspaceGet(w, r, nil) {
			return
		}
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/namespaces/team-a/queues/ondemand":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Queue","metadata":{"name":"ondemand","namespace":"team-a"},"spec":{"workspace":"team-a","queueClass":"OnDemand"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/h800-pure":
			_, _ = w.Write([]byte(`{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"InstanceType","metadata":{"name":"h800-pure"},"spec":{"cpu":8,"memory":"64Gi","gpu":1,"gpuType":"NVIDIA H800","rdma":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &capture.created)
			_, _ = w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockSrv.Close)
	_ = baseSrv

	s := newStandaloneTestServer(t, mockSrv.URL)
	srv := newTestHTTPServer(t, s)

	// 1. DevBox with queue=spot must be rejected with 400 BadRequest.
	code, respBody := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes", `{
		"name": "box-spot",
		"image": "pytorch:2.4",
		"queue": "spot",
		"instanceType": "h800-pure"
	}`)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting spot queue for devbox, got %d (%s)", code, respBody)
	}

	// 2. DevBox without explicit resourcePool/queue auto-defaults to "ondemand" and uses normalized hardware selectors.
	code2, respBody2 := postAuthedJSON(t, srv, "/v1/workspaces/team-a/devboxes", `{
		"name": "box-logical",
		"image": "pytorch:2.4",
		"instanceType": "h800-pure"
	}`)
	if code2 != http.StatusCreated {
		t.Fatalf("logical queue devbox = %d (%s), want 201", code2, respBody2)
	}
	meta, _ := capture.created["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	if labels[wellknown.LabelKueueQueueName] != wellknown.QueueOnDemand ||
		labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand ||
		labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("unexpected logical devbox labels: %+v", labels)
	}
	spec, _ := capture.created["spec"].(map[string]any)
	sched, _ := spec["scheduling"].(map[string]any)
	if sched["queueName"] != wellknown.QueueOnDemand || sched["priorityClassName"] != wellknown.PriorityDevBox {
		t.Fatalf("unexpected logical scheduling: %+v", sched)
	}
	nsSel, _ := sched["nodeSelector"].(map[string]any)
	if nsSel[wellknown.LabelGPUModel] != "h800" || nsSel[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected normalized nodeSelector: %+v", nsSel)
	}
	if _, hasProv := nsSel[wellknown.LabelCapacityProvisioning]; hasProv {
		t.Fatalf("DevBox logical placement must omit capacity.scclabs.dev/provisioning: %+v", nsSel)
	}
}
