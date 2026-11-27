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
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// callWithWorkspace performs one authenticated API call with an explicit
// workspace header, so a test can name a workspace that is not the one the
// caller's key is scoped to.
func callWithWorkspace(t *testing.T, srv *httptest.Server, method, path, ws, body string) (status int, raw []byte) {
	t.Helper()
	return doCall(t, srv, method, path, ws, body, nil)
}

// doCall is callWithWorkspace with extra request headers, for tests that need to
// send something the caller controls.
func doCall(t *testing.T, srv *httptest.Server, method, path, ws, body string, hdr map[string]string) (status int, raw []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testSecret)
	if ws != "" {
		req.Header.Set(api.HeaderWorkspace, ws)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s read: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

// errorBody is the structured failure every kp-apiserver endpoint answers with.
type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
	Retryable bool   `json:"retryable"`
}

// decodeErrorBody reads a structured error and reports the status it arrived with.
func decodeErrorBody(t *testing.T, status int, raw []byte) errorBody {
	t.Helper()
	if status < 300 {
		t.Fatalf("expected a failure, got %d (%s)", status, raw)
	}
	var body errorBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("invalid error body: %v (%s)", err, raw)
	}
	return body
}

// TestUnknownWorkspaceIsRejectedEverywhere pins the contract this guard exists
// for: a workspace the cluster does not have is a 404 that names the mistake.
//
// Before it, `KP_WORKSPACE=no-such-ws kpctl train list -o json` exited 0 with
// {"items":[],"total":0}: Kubernetes answers LIST against a namespace that does
// not exist with 200 and no items, so a typo was indistinguishable from an empty
// tenant on every workspace-scoped path, not only the list.
func TestUnknownWorkspaceIsRejectedEverywhere(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	const missing = "no-such-ws"
	cases := []struct {
		name   string
		method string
		path   string
		// ws travels as X-Kubeport-Workspace, the header kpctl sets on every
		// request; an empty ws means the workspace is named by the path or query.
		ws   string
		body string
	}{
		{name: "list", method: http.MethodGet, path: "/v1/trainjobs", ws: missing},
		{name: "get", method: http.MethodGet, path: "/v1/trainjobs/job-1", ws: missing},
		{name: "submit", method: http.MethodPost, path: "/v1/trainjobs", ws: missing,
			body: `{"metadata":{"name":"job-1"},"spec":{"workspace":"no-such-ws"}}`},
		{name: "query-workspace", method: http.MethodGet, path: "/v1/devboxes?workspace=" + missing},
		{name: "path-workspace", method: http.MethodGet, path: "/v1/workspaces/" + missing + "/devboxes"},
		{name: "workspace-overview", method: http.MethodGet, path: "/v1/workspaces/" + missing + "/overview"},
		{name: "metering", method: http.MethodGet, path: "/v1/metering?workspace=" + missing},
		{name: "workspace-metering", method: http.MethodGet, path: "/v1/workspaces/" + missing + "/metering"},
		{name: "metering-records", method: http.MethodGet, path: "/v1/workspaces/" + missing + "/meteringRecords"},
		{name: "overview-pods", method: http.MethodGet, path: "/v1/overview", ws: missing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := callWithWorkspace(t, srv, tc.method, tc.path, tc.ws, tc.body)
			if status != http.StatusNotFound {
				t.Fatalf("%s %s = %d, want 404 (body=%s)", tc.method, tc.path, status, raw)
			}
			body := decodeErrorBody(t, status, raw)
			if body.Code != api.CodeNotFound {
				t.Fatalf("%s %s code = %q, want %q (body=%s)", tc.method, tc.path, body.Code, api.CodeNotFound, raw)
			}
			if !strings.Contains(body.Message, missing) {
				t.Fatalf("%s %s message %q does not name the workspace", tc.method, tc.path, body.Message)
			}
			if !strings.Contains(body.Hint, "workspace list") {
				t.Fatalf("%s %s hint %q does not say how to find the workspaces that do exist", tc.method, tc.path, body.Hint)
			}
			// A caller that retried this would retry forever: the workspace is
			// not going to appear by itself. kpctl exits 1 on a non-retryable
			// error, which is the non-zero exit the P4-13 acceptance asserts.
			if body.Retryable {
				t.Fatalf("%s %s is marked retryable: %s", tc.method, tc.path, raw)
			}
		})
	}
}

// TestKnownWorkspaceStillWorks is the other half: the guard must not reject a
// workspace that does exist, and it must not close the one path a caller has for
// finding out what the workspace was called.
func TestKnownWorkspaceStillWorks(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	cases := []struct {
		name   string
		method string
		path   string
		ws     string
	}{
		{name: "list", method: http.MethodGet, path: "/v1/devboxes", ws: "team-a"},
		{name: "collection-by-path", method: http.MethodGet, path: "/v1/workspaces/team-a/devboxes"},
		{name: "workspace-overview", method: http.MethodGet, path: "/v1/workspaces/team-a/overview"},
		{name: "metering", method: http.MethodGet, path: "/v1/metering?workspace=team-a"},
		{name: "workspace-metering", method: http.MethodGet, path: "/v1/workspaces/team-a/metering"},
		{name: "metering-records", method: http.MethodGet, path: "/v1/workspaces/team-a/meteringRecords"},
		{name: "overview-pods", method: http.MethodGet, path: "/v1/overview", ws: "team-a"},
		{name: "overview-cluster", method: http.MethodGet, path: "/v1/overview"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := callWithWorkspace(t, srv, tc.method, tc.path, tc.ws, "")
			if status != http.StatusOK {
				t.Fatalf("%s %s = %d, want 200 (body=%s)", tc.method, tc.path, status, raw)
			}
		})
	}

	// Workspace is cluster-scoped, and `kpctl workspace list` is how a caller
	// finds out which workspace it meant to name. An unknown workspace in the
	// header must not take that away, or the hint on the 404 would point at a
	// command that answers with the same 404.
	var list struct {
		Total int `json:"total"`
	}
	status, raw := callWithWorkspace(t, srv, http.MethodGet, "/v1/workspaces", "no-such-ws", "")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/workspaces with an unknown workspace header = %d, want 200 (body=%s)", status, raw)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("GET /v1/workspaces: %v (%s)", err, raw)
	}
	if list.Total != 1 {
		t.Fatalf("GET /v1/workspaces total = %d, want the one workspace the cluster has", list.Total)
	}
}

// clusterCalls records every request a fake Kubernetes API server receives.
type clusterCalls struct {
	mu             sync.Mutex
	calls          []string
	impersonations []string
}

func (c *clusterCalls) add(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, r.Method+" "+r.URL.Path)
	if user := r.Header.Get("Impersonate-User"); user != "" {
		c.impersonations = append(c.impersonations, r.Method+" "+r.URL.Path+" as "+user)
	}
	for _, group := range r.Header.Values("Impersonate-Group") {
		c.impersonations = append(c.impersonations, r.Method+" "+r.URL.Path+" group "+group)
	}
}

func (c *clusterCalls) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func (c *clusterCalls) impersonated() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.impersonations...)
}

func (c *clusterCalls) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = nil
}

func (c *clusterCalls) count(prefix string) int {
	n := 0
	for _, call := range c.snapshot() {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

// newWorkspaceGuardFakeCluster is a Kubernetes API server that knows one
// workspace and records what it is asked.
//
// workspaceStatus is how a Workspace GET answers, and the three answers the guard
// must tell apart are the point of the feature: 200 (only "team-a" exists),
// 403 (kp-apiserver's ServiceAccount may not read workspaces in this deployment)
// and 500 (the API server is unwell). Only the 200-and-not-found answer says
// anything about absence.
func newWorkspaceGuardFakeCluster(t *testing.T, workspaceStatus int) (*httptest.Server, *clusterCalls) {
	t.Helper()
	calls := &clusterCalls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.add(r)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, workspaceAPIPath+"/") {
			switch workspaceStatus {
			case http.StatusOK:
				_ = serveWorkspaceGet(w, r, fakeWorkspaces)
			case http.StatusForbidden:
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden",` +
					`"message":"workspaces.workspace.scclabs.dev is forbidden: User \"system:serviceaccount:kubeport:kp-apiserver\" cannot get resource \"workspaces\"","code":403}`))
			default:
				w.WriteHeader(workspaceStatus)
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"InternalError",` +
					`"message":"an error on the server has prevented the request from succeeding","code":500}`))
			}
			return
		}
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case r.Method == http.MethodPost:
			// A create the guard let through. Echo the submitted object back with
			// a 201: the test then asserts the request arrived, not what it held.
			raw, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			if json.Valid(raw) {
				_, _ = w.Write(raw)
				return
			}
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-1"}}`))
		default:
			// Any read reaches here looking for a list, and the point of this
			// fake is which requests arrive, not what they find.
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

// TestUnknownWorkspaceSubmitNeverReachesTheCluster pins that a submit naming a
// workspace that does not exist writes nothing: the request is refused at the
// door, after exactly one read of the Workspace object and no create.
func TestUnknownWorkspaceSubmitNeverReachesTheCluster(t *testing.T) {
	k8sSrv, calls := newWorkspaceGuardFakeCluster(t, http.StatusOK)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	status, raw := callWithWorkspace(t, srv, http.MethodPost, "/v1/trainjobs", "no-such-ws",
		`{"metadata":{"name":"job-1"},"spec":{"workspace":"no-such-ws","workers":1}}`)
	if status != http.StatusNotFound {
		t.Fatalf("POST /v1/trainjobs = %d, want 404 (body=%s)", status, raw)
	}
	if body := decodeErrorBody(t, status, raw); body.Code != api.CodeNotFound {
		t.Fatalf("POST /v1/trainjobs code = %q, want %q", body.Code, api.CodeNotFound)
	}

	for _, call := range calls.snapshot() {
		if strings.HasPrefix(call, http.MethodPost) {
			t.Fatalf("submit against an unknown workspace wrote to the cluster: %v", calls.snapshot())
		}
	}
	want := http.MethodGet + " " + workspaceAPIPath + "/no-such-ws"
	if got := calls.snapshot(); len(got) != 1 || got[0] != want {
		t.Fatalf("cluster saw %v, want exactly [%s]", got, want)
	}

	// The same submit into a workspace that exists goes through, so the guard is
	// refusing the workspace and not the request.
	calls.reset()
	status, raw = callWithWorkspace(t, srv, http.MethodPost, "/v1/trainjobs", "team-a",
		`{"metadata":{"name":"job-1"},"spec":{"workspace":"team-a","workers":1}}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/trainjobs into team-a = %d, want 201 (body=%s)", status, raw)
	}
	if n := calls.count(http.MethodPost); n != 1 {
		t.Fatalf("cluster creates = %d, want 1 (%v)", n, calls.snapshot())
	}
}

// TestWorkspaceCheckNeverTurnsPermissionIntoAbsence is the invariant the guard
// must never break: the read runs as kp-apiserver's own ServiceAccount, so a
// permission error is a fact about kp-apiserver's RBAC and not about the
// workspace. Reporting it as "no such workspace" would send a caller to create a
// workspace that is already there.
func TestWorkspaceCheckNeverTurnsPermissionIntoAbsence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "forbidden", status: http.StatusForbidden},
		{name: "cluster-unwell", status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8sSrv, calls := newWorkspaceGuardFakeCluster(t, tc.status)
			s := newStandaloneTestServer(t, k8sSrv.URL)
			srv := newTestHTTPServer(t, s)

			// A workspace that exists and one that does not: while the check is
			// inconclusive neither may be reported absent. The cluster answers
			// both with an empty list, which is what the caller gets.
			for _, ws := range []string{"team-a", "no-such-ws"} {
				status, raw := callWithWorkspace(t, srv, http.MethodGet, "/v1/trainjobs", ws, "")
				if status != http.StatusOK {
					t.Fatalf("GET /v1/trainjobs (workspace %s, check answers %d) = %d, want the cluster's own 200 (body=%s)",
						ws, tc.status, status, raw)
				}
			}

			// The check ran for each request and then got out of the way.
			if n := calls.count(http.MethodGet + " " + workspaceAPIPath + "/"); n != 2 {
				t.Fatalf("workspace reads = %d, want one per request (%v)", n, calls.snapshot())
			}
		})
	}
}

// TestWorkspaceCheckRunsAsTheServerIdentity pins which identity performs the
// read. kp-apiserver reaches the cluster as its own ServiceAccount, so the answer
// is a fact about the workspace and not about the caller's RBAC: run as the
// caller instead, and anyone who may not read Workspace objects would start
// seeing 404s for workspaces that exist.
func TestWorkspaceCheckRunsAsTheServerIdentity(t *testing.T) {
	k8sSrv, calls := newWorkspaceGuardFakeCluster(t, http.StatusOK)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// A caller asking to be impersonated: the request still has to reach the
	// cluster as kp-apiserver, or the check would inherit whatever RBAC the
	// caller names.
	status, raw := doCall(t, srv, http.MethodGet, "/v1/devboxes", "team-a", "", map[string]string{
		"Impersonate-User":  "alice",
		"Impersonate-Group": "system:masters",
	})
	if status != http.StatusOK {
		t.Fatalf("GET /v1/devboxes = %d, want 200 (body=%s)", status, raw)
	}

	read := http.MethodGet + " " + workspaceAPIPath + "/team-a"
	if n := calls.count(read); n != 1 {
		t.Fatalf("workspace reads = %d, want 1 (%v)", n, calls.snapshot())
	}
	if got := calls.impersonated(); len(got) != 0 {
		t.Fatalf("cluster calls carried caller impersonation %v; the check must run as kp-apiserver's ServiceAccount", got)
	}
}

// TestWorkspaceCheckSkipsClusterScopedCalls pins the boundary of the guard: a
// call that resolves to no workspace has nothing to verify and must not pay for
// a read it cannot use.
func TestWorkspaceCheckSkipsClusterScopedCalls(t *testing.T) {
	k8sSrv, calls := newWorkspaceGuardFakeCluster(t, http.StatusOK)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// A namespaced kind listed across every workspace: no workspace was named.
	if status, raw := callWithWorkspace(t, srv, http.MethodGet, "/v1/trainjobs", "", ""); status != http.StatusOK {
		t.Fatalf("cluster-wide list = %d, want 200 (body=%s)", status, raw)
	}
	if n := calls.count(http.MethodGet + " " + workspaceAPIPath + "/"); n != 0 {
		t.Fatalf("workspace reads for a cluster-wide call = %d, want 0 (%v)", n, calls.snapshot())
	}
}

// TestWorkspaceCheckSurvivesADeadCluster covers the check's own failure mode:
// when the cluster cannot be reached at all, the request must be answered on its
// own terms rather than turn into a 404 that blames a workspace.
func TestWorkspaceCheckSurvivesADeadCluster(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	srv := newTestHTTPServer(t, s)

	status, raw := callWithWorkspace(t, srv, http.MethodGet, "/v1/trainjobs", "team-a", "")
	body := decodeErrorBody(t, status, raw)
	if body.Code == api.CodeNotFound {
		t.Fatalf("an unreachable cluster was reported as a missing workspace: %s", raw)
	}
	if status != http.StatusBadGateway || !body.Retryable {
		t.Fatalf("unreachable cluster = %d %+v, want a retryable 502 from the cluster's own failure", status, body)
	}
}

// TestKpctlReportsTheCodeRESTReturned is the caller-visible half of the contract:
// what kpctl exits with has to match what the API server said.
//
// `kpctl train list` is one GET /v1/trainjobs with the workspace header and
// `kpctl train submit` one POST of the same path, so those are the two calls made
// here through the real client. apiclient returns an API error body verbatim, so
// the code asserted below is the code kpctl prints in agent mode.
func TestKpctlReportsTheCodeRESTReturned(t *testing.T) {
	k8sSrv, _ := newFakeLocalAPIServer(t)
	s := newStandaloneTestServer(t, k8sSrv.URL)
	srv := newTestHTTPServer(t, s)

	// A config file of its own and no inherited KP_* variables, so this test
	// talks to the server it just started and not to whatever the developer's
	// shell or ~/.kubeport/config.yaml point at.
	t.Setenv(ui.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))
	for _, env := range []string{ui.EnvContext, ui.EnvServer, ui.EnvAPIKey, ui.EnvWorkspace} {
		t.Setenv(env, "")
	}
	cl, err := apiclient.NewClient(&ui.Attributes{
		ServerURL: srv.URL,
		APIKey:    testSecret,
		Workspace: "no-such-ws",
	})
	if err != nil {
		t.Fatalf("apiclient.NewClient: %v", err)
	}

	var out any
	calls := []struct {
		name string
		err  error
	}{
		{name: "list", err: cl.Get(t.Context(), "/v1/trainjobs", &out)},
		{name: "submit", err: cl.Post(t.Context(), "/v1/trainjobs", map[string]any{"metadata": map[string]any{"name": "job-1"}}, &out)},
	}
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			var uiErr *ui.Error
			if !ui.AsError(call.err, &uiErr) {
				t.Fatalf("kpctl %s against an unknown workspace = %v, want a structured *ui.Error", call.name, call.err)
			}
			if uiErr.Code != api.CodeNotFound {
				t.Fatalf("kpctl %s code = %q, want %q: REST and kpctl must report the same code", call.name, uiErr.Code, api.CodeNotFound)
			}
			if uiErr.Retryable {
				t.Fatalf("kpctl %s marked the failure retryable: %+v", call.name, uiErr)
			}
			if !strings.Contains(uiErr.Message, "no-such-ws") {
				t.Fatalf("kpctl %s message %q does not name the workspace", call.name, uiErr.Message)
			}
		})
	}
}
