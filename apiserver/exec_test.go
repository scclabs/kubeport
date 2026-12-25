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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain"
)

func TestResolveWorkloadPodGenericOwnersAndRank(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveNamespaceGet(w, r, nil) {
			return
		}
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.1"}`))
		case "/api/v1/namespaces/team-a/pods":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[
				{"metadata":{"name":"job-big-w0","namespace":"team-a","labels":{"batch.kubernetes.io/job-completion-index":"0"},"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"job-big-master"}]},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running"}},
				{"metadata":{"name":"job-big-w1","namespace":"team-a","labels":{"batch.kubernetes.io/job-completion-index":"1"},"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"job-big-master"}]},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Pending"}}
			]}`))
		case "/apis/batch/v1/namespaces/team-a/jobs":
			_, _ = w.Write([]byte(`{"apiVersion":"batch/v1","kind":"JobList","items":[{"metadata":{"name":"job-big-master","ownerReferences":[{"apiVersion":"training.scclabs.dev/v1alpha1","kind":"TrainTask","name":"job-big"}]}}]}`))
		case "/apis/apps/v1/namespaces/team-a/replicasets", "/apis/apps/v1/namespaces/team-a/statefulsets":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), "gpu-bj-1")
	if err != nil {
		t.Fatal(err)
	}
	tjKind, ok := s.kinds.Lookup("TrainTask")
	if !ok {
		t.Fatal("TrainTask not registered")
	}

	rank0 := int32(0)
	pod0, err := s.resolveWorkloadPod(t.Context(), sc, &tjKind, "job-big", "team-a", "", "", &rank0, nil, true)
	if err != nil || pod0.Name != "job-big-w0" {
		t.Fatalf("resolve rank 0 = (%v, %v), want job-big-w0", pod0, err)
	}

	rank1 := int32(1)
	if _, err := s.resolveWorkloadPod(t.Context(), sc, &tjKind, "job-big", "team-a", "", "", &rank1, nil, true); !isAPIError(err, http.StatusConflict, "POD_NOT_RUNNING") {
		t.Fatalf("resolve pending rank 1 = %v, want 409 POD_NOT_RUNNING", err)
	}
}

func TestExecRejectionsBeforeCluster(t *testing.T) {
	var calls []string
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"34","gitVersion":"v1.34.1"}`))
			return
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		http.NotFound(w, r)
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), "gpu-bj-1")
	if err != nil {
		t.Fatal(err)
	}
	dbKind, _ := s.kinds.Lookup("DevBox")

	for _, tc := range []struct {
		name string
		ns   string
		body string
	}{
		{"bad name", "team-a", `{"command":["true"]}`},
		{"no command", "team-a", `{"rank":1}`},
		{"negative timeout", "team-a", `{"command":["true"],"timeoutSeconds":-5}`},
		{"unknown field", "team-a", `{"command":["true"],"bogus":1}`},
		{"broken body", "team-a", `{"command":`},
	} {
		rec := httptest.NewRecorder()
		name := "box-1"
		if tc.name == "bad name" {
			name = "../bad"
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/namespaces/team-a/devboxes/"+name+":exec", strings.NewReader(tc.body))
		s.execWorkload(rec, req, sc, &dbKind, schema.GroupVersionResource{}, name, tc.ns)
		if !isJSONError(t, rec, http.StatusBadRequest, api.CodeBadRequest) {
			t.Fatalf("%s: got %d %s, want 400", tc.name, rec.Code, rec.Body.String())
		}
	}

	_ = domain.CoreKinds

	if len(calls) != 0 {
		t.Fatalf("rejected requests reached cluster: %v", calls)
	}
}

func isAPIError(err error, status int, code string) bool {
	var ae *api.Error
	return errors.As(err, &ae) && ae.Status == status && ae.Code == code
}

func isJSONError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) bool {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code == status && body.Code == code
}
