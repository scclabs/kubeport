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
	"net/http"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// execRequest is the body of POST /api/v1/sandboxclaims/{claim}:exec.
type execRequest struct {
	Command   []string `json:"command"`
	Container string   `json:"container,omitempty"`
}

// maxExecOutput caps buffered stdout/stderr per exec call so a chatty sandbox
// command cannot OOM-kill kp-apiserver.
const maxExecOutput = 4 << 20

// execResponse is what an agent gets back: the two streams and the exit code.
//
// It is JSON rather than a raw byte stream because the caller is usually an
// agent, not a terminal: it needs stdout, stderr and the exit status
// separately, and a raw stream would leave it parsing markers out of one
// buffer. Interactive TTY sessions are the SSH gateway's job.
type execResponse struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
}

// execSandbox runs a command inside a claimed sandbox and returns its output.
//
// The pod is resolved from the claim's status, so the caller never has to know
// which pool node the sandbox landed on. Everything runs as the caller's
// impersonated identity against the local cluster, exactly like every other
// request: the API server cannot exec into anything the caller's workspace RBAC forbids.
func (s *Server) execSandbox(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, claim, ns string) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req execRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("exec body: "+err.Error(), `{"command": ["sh","-c","echo hi"]}`))
		return
	}
	if len(req.Command) == 0 {
		writeErr(w, api.BadRequest("exec needs a command", `{"command": ["sh","-c","echo hi"]}`))
		return
	}
	if ns == "" {
		writeErr(w, api.BadRequest("exec needs a workspace", "pass --workspace so the API server knows which namespace the sandbox is in"))
		return
	}

	pod, err := s.sandboxPod(r, sc, kind, claim, ns)
	if err != nil {
		writeErr(w, err)
		return
	}
	container := req.Container
	if container == "" && len(pod.Spec.Containers) > 0 {
		container = pod.Spec.Containers[0].Name
	}

	stdout := newBoundedBuffer(maxExecOutput)
	stderr := newBoundedBuffer(maxExecOutput)
	runErr := s.streamExec(r.Context(), sc, pod, container, req.Command,
		remotecommand.StreamOptions{Stdout: stdout, Stderr: stderr})
	resp := execResponse{
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.Truncated() || stderr.Truncated(),
	}
	if runErr != nil {
		// A non-zero exit is the command's result, not an API server failure:
		// report it with the output so an agent can act on it.
		resp.ExitCode = 1
		if se, ok := runErr.(interface{ ExitStatus() int }); ok {
			resp.ExitCode = se.ExitStatus()
		}
		if resp.Stderr == "" {
			resp.Stderr = runErr.Error()
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// sandboxPod resolves the pod backing a claim.
//
// The claim names its sandbox; the sandbox's status names its pod. Falling back
// to the sandbox's own name covers the window between binding and the first
// status write, when the pod already exists but nothing has recorded its name.
func (s *Server) sandboxPod(r *http.Request, sc *scoped, kind *kinds.Kind, claim, ns string) (*corev1.Pod, error) {
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}
	res := sc.dyn.Resource(kinds.GVR(kind)).Namespace(ns)
	obj, err := res.Get(r.Context(), claim, metav1.GetOptions{})
	if err != nil {
		return nil, FromAPI(err)
	}
	str := func(fields ...string) string {
		cur := obj.Object
		for i, f := range fields {
			v, ok := cur[f].(map[string]any)
			if !ok {
				if i == len(fields)-1 {
					s, _ := cur[f].(string)
					return s
				}
				return ""
			}
			cur = v
		}
		return ""
	}

	name := str("status", "podName")
	if name == "" {
		name = str("status", "sandboxName")
	}
	if name == "" {
		return nil, &api.Error{Status: http.StatusConflict, Code: "NOT_BOUND",
			Message: "claim " + claim + " has no bound sandbox yet",
			Hint:    "retry with --wait, or check the claim's status.phase"}
	}
	name = strings.TrimSpace(name)
	if !validVolumeName(name) {
		return nil, api.BadRequest("invalid sandbox pod name "+name, "")
	}

	// Check exact pod name, then "<sandbox>-sbx" (sandboxpack.PodName), then
	// label selectors matching Sandbox pods.
	for _, candidate := range []string{name, name + "-sbx"} {
		if pod, err := cs.CoreV1().Pods(ns).Get(r.Context(), candidate, metav1.GetOptions{}); err == nil {
			return pod, nil
		}
	}
	for _, sel := range []string{
		"sandbox.scclabs.dev/sandbox=" + name,
		"app.kubernetes.io/name=" + name,
	} {
		pods, err := cs.CoreV1().Pods(ns).List(r.Context(), metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return nil, FromAPI(err)
		}
		if len(pods.Items) > 0 {
			return &pods.Items[0], nil
		}
	}
	return nil, &api.Error{Status: http.StatusNotFound, Code: "NO_POD",
		Message: "sandbox " + name + " has no pod in " + ns,
		Hint:    "the sandbox may still be starting; check `kpctl sandbox list`"}
}

// syncBuffer is a bounded bytes.Buffer the SPDY executor can write from its own
// goroutine while the handler reads it after Stream returns. Excess bytes are
// drained without error so the remote process never blocks on a broken pipe.
type syncBuffer struct {
	mu        sync.Mutex
	buf       []byte
	limit     int
	truncated bool
}

func newBoundedBuffer(limit int) *syncBuffer {
	return &syncBuffer{limit: limit}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		b.buf = append(b.buf, p...)
		return len(p), nil
	}
	rem := b.limit - len(b.buf)
	if rem > 0 {
		if len(p) <= rem {
			b.buf = append(b.buf, p...)
		} else {
			b.buf = append(b.buf, p[:rem]...)
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func (b *syncBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
