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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// Worker pod labels, as modules/train/pkg/trainpack writes them. They are
// spelled out here for the same reason stream.go spells out the job label: the
// module's constants are not importable across the module boundary, and the
// label is the addressing contract between the two sides.
const (
	labelTrainJob  = "kubeport.scclabs.dev/job"
	labelTrainRank = "kubeport.scclabs.dev/rank"
)

// execRequest is the body of the exec actions: POST
// /api/v1/sandboxclaims/{claim}:exec and POST /api/v1/trainjobs/{job}:exec.
type execRequest struct {
	Command   []string `json:"command"`
	Container string   `json:"container,omitempty"`
	// Rank picks one worker of a TrainJob. A sandbox claim is a single pod, so
	// a rank there is refused rather than ignored: dropping it silently would
	// run the command somewhere and look like it had worked.
	Rank int32 `json:"rank,omitempty"`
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
	req, ok := readExecBody(w, r)
	if !ok {
		return
	}
	if req.Rank != 0 {
		writeErr(w, api.BadRequest("exec on a sandbox claim has no rank",
			"a claim is one pod; --rank belongs to a TrainJob, whose ranks are addressable pods"))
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
	writeJSON(w, http.StatusOK, s.runExec(r.Context(), sc, pod, req.Container, req.Command))
}

// execTrainJob runs a command inside one worker rank of a TrainJob.
//
// The rank is the point of the action. A hung job prints nothing on any of its
// pods, so `:logs` can say a job is stuck but never which rank is stuck where;
// aiming a command at rank 7 is what turns that into an answer. It is
// deliberately not a shell: no TTY, no stdin, one command, one JSON result, so
// an agent can drive it and a hang cannot hold a session open forever.
//
// The caller names a job and a rank and the server finds the pod from the job's
// own worker labels. A pod name is never accepted, because a pod name is a way
// around the job: the workspace RBAC grid grants pods/exec through a workload's
// tenancy, and resolving the pod here keeps the action on that grid instead of
// letting the API surface address arbitrary pods.
func (s *Server) execTrainJob(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, job, ns string) {
	req, ok := readExecBody(w, r)
	if !ok {
		return
	}
	if ns == "" {
		writeErr(w, api.BadRequest("exec needs a workspace", "pass --workspace so the API server knows which namespace the job is in"))
		return
	}

	pod, err := s.trainJobPod(r, sc, kind, job, ns, req.Rank)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.runExec(r.Context(), sc, pod, req.Container, req.Command))
}

// readExecBody parses an exec body, writing the error response itself and
// reporting whether the caller may continue.
func readExecBody(w http.ResponseWriter, r *http.Request) (*execRequest, bool) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}
	var req execRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("exec body: "+err.Error(), `{"command": ["sh","-c","echo hi"]}`))
		return nil, false
	}
	if len(req.Command) == 0 {
		writeErr(w, api.BadRequest("exec needs a command", `{"command": ["sh","-c","echo hi"]}`))
		return nil, false
	}
	return &req, true
}

// runExec streams one command through one container and returns the caller's
// JSON view of it: both streams, the command's own exit code, and whether the
// output had to be cut off at maxExecOutput.
func (s *Server) runExec(ctx context.Context, sc *scoped, pod *corev1.Pod, container string, command []string) execResponse {
	if container == "" && len(pod.Spec.Containers) > 0 {
		container = pod.Spec.Containers[0].Name
	}

	stdout := newBoundedBuffer(maxExecOutput)
	stderr := newBoundedBuffer(maxExecOutput)
	runErr := s.streamExec(ctx, sc, pod, container, command,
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
	return resp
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

	name := nestedString(obj.Object, "status", "podName")
	if name == "" {
		name = nestedString(obj.Object, "status", "sandboxName")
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

// trainJobPod resolves the pod backing one rank of a job.
//
// The job is read first, which is what makes the failure honest: the rank is
// checked against spec.workers, so a rank that cannot exist says so instead of
// looking like a pod that has not started, and the job's phase is what the
// no-pod error is explained with (still starting, or over). Only then are the
// pods listed, by the module's own worker labels, and only a Running pod is
// usable -- exec into a terminated container is a stream that immediately ends,
// which reads like an empty result rather than like a refusal.
func (s *Server) trainJobPod(r *http.Request, sc *scoped, kind *kinds.Kind, job, ns string, rank int32) (*corev1.Pod, error) {
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}
	res := sc.dyn.Resource(kinds.GVR(kind)).Namespace(ns)
	obj, err := res.Get(r.Context(), job, metav1.GetOptions{})
	if err != nil {
		return nil, FromAPI(err)
	}

	// Workers is required, but a job that somehow carries a zero is read as
	// one worker rather than as a job whose only rank is out of range.
	workers, _ := nestedInt(obj.Object, "spec", "workers")
	if workers < 1 {
		workers = 1
	}
	// Both ends of the range in one check, because a negative rank is not a
	// rank either, and this is the only place with the authority to say so.
	if rank < 0 || int64(rank) >= workers {
		return nil, &api.Error{Status: http.StatusBadRequest, Code: api.CodeBadRequest,
			Message: fmt.Sprintf("TrainJob %s has %s; rank %d does not exist", job, pluralWorkers(workers), rank),
			Hint:    fmt.Sprintf("ranks are 0-based and run from 0 to %d", workers-1)}
	}
	phase := nestedString(obj.Object, "status", "phase")

	sel := strings.Join([]string{
		labelTrainJob + "=" + job,
		wellknown.LabelWorkloadKind + "=train",
		labelTrainRank + "=" + strconv.Itoa(int(rank)),
	}, ",")
	pods, err := cs.CoreV1().Pods(ns).List(r.Context(), metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, FromAPI(err)
	}
	for i := range pods.Items {
		if pods.Items[i].Status.Phase == corev1.PodRunning {
			return &pods.Items[i], nil
		}
	}
	if len(pods.Items) > 0 {
		return nil, &api.Error{Status: http.StatusConflict, Code: "RANK_NOT_RUNNING",
			Message: fmt.Sprintf("rank %d of TrainJob %s is %s, not Running", rank, job, pods.Items[0].Status.Phase),
			Hint:    "a rank can only be exec'd while its container is running; check `kpctl train get " + job + "`"}
	}
	hint := "the rank may not have started yet; `kpctl train get " + job + "` shows the phase"
	switch phase {
	case "", wellknown.PhasePending, wellknown.PhaseStarting, wellknown.PhaseRunning:
		// The job is on its way up, or up without this rank: it is not there yet.
	default:
		hint = "TrainJob " + job + " is " + phase + ", so its ranks have no running container to exec into"
	}
	return nil, &api.Error{Status: http.StatusNotFound, Code: "POD_NOT_FOUND",
		Message: fmt.Sprintf("TrainJob %s has no pod for rank %d in %s", job, rank, ns),
		Hint:    hint}
}

func pluralWorkers(n int64) string {
	if n == 1 {
		return "1 worker"
	}
	return strconv.FormatInt(n, 10) + " workers"
}

// nestedString reads a string field out of an unstructured object, returning ""
// for anything absent or of another type.
func nestedString(obj map[string]any, fields ...string) string {
	v, _, _ := unstructured.NestedString(obj, fields...)
	return v
}

// nestedInt reads a whole number out of an unstructured object.
//
// The dynamic client preserves an integer as int64, but an object built in
// process may hold any of the int widths or a float64, and the number is the
// same number in all of them: a type assertion that failed would report a
// broken field where the value is right there.
func nestedInt(obj map[string]any, fields ...string) (int64, bool) {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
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
