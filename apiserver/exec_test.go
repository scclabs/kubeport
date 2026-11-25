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

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// TestTrainJobPodResolvesByJobAndRankLabels is the addressing contract: a rank
// is found from the job's own worker labels, never from a caller-supplied pod
// name, and the reasons a rank cannot be used are told apart from each other.
func TestTrainJobPodResolvesByJobAndRankLabels(t *testing.T) {
	var selectors []string
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs/job-big":
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-big","namespace":"team-a"},"spec":{"workers":4},"status":{"phase":"Running"}}`))
		case "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs/job-late":
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-late","namespace":"team-a"},"spec":{"workers":8},"status":{"phase":"Pending"}}`))
		case "/api/v1/namespaces/team-a/pods":
			sel := r.URL.Query().Get("labelSelector")
			selectors = append(selectors, sel)
			switch {
			case strings.Contains(sel, "rank=2"):
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"job-big-2","namespace":"team-a","labels":{"kubeport.scclabs.dev/workload-kind":"train"}},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Running"}}]}`))
			case strings.Contains(sel, "rank=3"):
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"job-big-3","namespace":"team-a"},"spec":{"containers":[{"name":"main"}]},"status":{"phase":"Pending"}}]}`))
			default:
				_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	k, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}
	reqFor := func(job string) *http.Request {
		return httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/team-a/trainjobs/"+job+":exec", http.NoBody)
	}

	pod, err := s.trainJobPod(reqFor("job-big"), sc, &k, "job-big", "team-a", 2)
	if err != nil || pod.Name != "job-big-2" {
		t.Fatalf("trainJobPod rank 2 = (%v, %v), want job-big-2", pod, err)
	}
	last := selectors[len(selectors)-1]
	for _, want := range []string{
		"kubeport.scclabs.dev/job=job-big",
		"kubeport.scclabs.dev/workload-kind=train",
		"kubeport.scclabs.dev/rank=2",
	} {
		if !strings.Contains(last, want) {
			t.Fatalf("selector %q missing %q", last, want)
		}
	}

	// A pod that exists but is not Running is a conflict, not a missing rank:
	// the rank is there, it just has nothing to exec into yet.
	if _, err := s.trainJobPod(reqFor("job-big"), sc, &k, "job-big", "team-a", 3); !isAPIError(err, http.StatusConflict, "RANK_NOT_RUNNING") {
		t.Fatalf("rank 3 = %v, want 409 RANK_NOT_RUNNING", err)
	}
	// A rank past the job's worker count cannot ever exist, so it is refused
	// against the spec rather than reported as a pod that has not appeared.
	if _, err := s.trainJobPod(reqFor("job-big"), sc, &k, "job-big", "team-a", 4); !isAPIError(err, http.StatusBadRequest, api.CodeBadRequest) {
		t.Fatalf("rank 4 of a 4-worker job = %v, want 400", err)
	}
	if _, err := s.trainJobPod(reqFor("job-big"), sc, &k, "job-big", "team-a", -1); !isAPIError(err, http.StatusBadRequest, api.CodeBadRequest) {
		t.Fatalf("rank -1 = %v, want 400 rather than a pod that was never going to appear", err)
	}
	// No pod and a job that is still coming up: the hint has to say so, because
	// the same 404 on a finished job means something else entirely.
	_, err = s.trainJobPod(reqFor("job-late"), sc, &k, "job-late", "team-a", 0)
	if !isAPIError(err, http.StatusNotFound, "POD_NOT_FOUND") {
		t.Fatalf("rank 0 of a pending job = %v, want 404 POD_NOT_FOUND", err)
	}
	var ae *api.Error
	if errors.As(err, &ae) && !strings.Contains(ae.Hint, "not have started") {
		t.Fatalf("pending job hint = %q, want it to say the rank has not started", ae.Hint)
	}
	// A job that does not exist is a not-found from the job itself.
	if _, err := s.trainJobPod(reqFor("job-missing"), sc, &k, "job-missing", "team-a", 0); err == nil {
		t.Fatal("trainJobPod on a missing job = nil, want an error")
	}
}

// TestExecRejectionsHappenBeforeTheCluster pins the cheap half of the contract:
// a malformed request is answered from the request alone, so an agent that gets
// the body wrong is told what was wrong with it instead of being sent to look
// at a job that was never asked about.
func TestExecRejectionsHappenBeforeTheCluster(t *testing.T) {
	var calls []string
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
			return
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		http.NotFound(w, r)
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	trainKind, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}
	claimKind, err := kinds.LookupKind("SandboxClaim")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		ns     string
		body   string
		status int
		code   string
	}{
		{"no workspace", "", `{"command":["true"]}`, http.StatusBadRequest, api.CodeBadRequest},
		{"no command", "team-a", `{"rank":1}`, http.StatusBadRequest, api.CodeBadRequest},
		{"broken body", "team-a", `{"command":`, http.StatusBadRequest, api.CodeBadRequest},
		{"command is not a list", "team-a", `{"command":"true"}`, http.StatusBadRequest, api.CodeBadRequest},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/team-a/trainjobs/job-big:exec", strings.NewReader(tc.body))
		s.execTrainJob(rec, req, sc, &trainKind, "job-big", tc.ns)
		if !isJSONError(t, rec, tc.status, tc.code) {
			t.Fatalf("%s: train exec = %d %s", tc.name, rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		req = httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/team-a/sandboxclaims/claim-1:exec", strings.NewReader(tc.body))
		s.execSandbox(rec, req, sc, &claimKind, "claim-1", tc.ns)
		if !isJSONError(t, rec, tc.status, tc.code) {
			t.Fatalf("%s: sandbox exec = %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// A sandbox is one pod, so a rank there is a misunderstanding worth naming
	// rather than a field to drop: the command would otherwise run in the only
	// pod and look like it had honoured the rank.
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/team-a/sandboxclaims/claim-1:exec", strings.NewReader(`{"command":["true"],"rank":1}`))
	s.execSandbox(rec, req, sc, &claimKind, "claim-1", "team-a")
	if !isJSONError(t, rec, http.StatusBadRequest, api.CodeBadRequest) {
		t.Fatalf("sandbox exec with rank = %d %s, want 400", rec.Code, rec.Body.String())
	}

	if len(calls) != 0 {
		t.Fatalf("rejected requests reached the cluster: %v", calls)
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
