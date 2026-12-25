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
	"net/http"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain"
)

type execRequest struct {
	Command        []string `json:"command"`
	Container      string   `json:"container,omitempty"`
	Pod            string   `json:"pod,omitempty"`
	Role           string   `json:"role,omitempty"`
	Rank           *int32   `json:"rank,omitempty"`
	Replica        *int32   `json:"replica,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

const (
	maxExecOutput          = 1 << 20 // 1 MiB per stdout/stderr stream (S-14)
	defaultExecTimeoutSecs = 60
	maxExecTimeoutSecs     = 300
)

type execResponse struct {
	Pod       string `json:"pod,omitempty"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (s *Server) execWorkload(w http.ResponseWriter, r *http.Request, sc *scoped, kind *domain.Kind, gvr schema.GroupVersionResource, name, ns string) {
	if !kind.Namespaced {
		writeErr(w, api.BadRequest(kind.Kind+" is cluster-scoped and has no pods to exec into", ""))
		return
	}
	if !validResourceName(name) {
		writeErr(w, api.BadRequest("invalid resource name "+name, ""))
		return
	}
	req, ok := readExecBody(w, r)
	if !ok {
		return
	}

	// Enforce process-wide concurrent SPDY exec cap (S-14).
	if s.execSem != nil {
		select {
		case s.execSem <- struct{}{}:
			defer func() { <-s.execSem }()
		default:
			writeErr(w, api.TooManyRequests("gateway concurrent exec session capacity reached", "wait for active exec commands to finish and retry"))
			return
		}
	}

	pod, err := s.resolveWorkloadPodWithGVR(r.Context(), sc, kind, gvr, name, ns, req.Pod, req.Role, req.Rank, req.Replica, true)
	if err != nil {
		writeErr(w, err)
		return
	}

	container, cErr := selectPodContainer(pod, req.Container)
	if cErr != nil {
		writeErr(w, cErr)
		return
	}

	timeoutSecs := req.TimeoutSeconds
	if timeoutSecs == 0 {
		timeoutSecs = defaultExecTimeoutSecs
	} else if timeoutSecs > maxExecTimeoutSecs {
		timeoutSecs = maxExecTimeoutSecs
	}
	execCtx, cancel := context.WithTimeout(r.Context(), time.Duration(timeoutSecs)*time.Second)
	defer cancel()

	resp := s.runExec(execCtx, sc, pod, container, req.Command)
	resp.Pod = pod.Name
	writeJSON(w, http.StatusOK, resp)
}

func readExecBody(w http.ResponseWriter, r *http.Request) (*execRequest, bool) {
	rawBody, err := api.ReadBody(r)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}
	var req execRequest
	if err := api.UnmarshalBodyStrict(rawBody, &req); err != nil {
		writeErr(w, api.BadRequest("exec body: "+err.Error(), `{"command": ["sh","-c","echo hi"]}`))
		return nil, false
	}
	if len(req.Command) == 0 {
		writeErr(w, api.BadRequest("exec needs a command", `{"command": ["sh","-c","echo hi"]}`))
		return nil, false
	}
	if req.TimeoutSeconds < 0 {
		writeErr(w, api.BadRequest("timeoutSeconds must be non-negative", "pass a timeout between 1 and 300 seconds"))
		return nil, false
	}
	return &req, true
}

func selectPodContainer(pod *corev1.Pod, requested string) (string, *api.Error) {
	if requested == "" {
		if len(pod.Spec.Containers) == 0 {
			return "", &api.Error{
				Status:  http.StatusConflict,
				Code:    "NO_CONTAINER",
				Message: "pod " + pod.Name + " has no containers",
				Hint:    "the pod may still be initializing",
			}
		}
		return pod.Spec.Containers[0].Name, nil
	}
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == requested {
			return requested, nil
		}
	}
	for i := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[i].Name == requested {
			return requested, nil
		}
	}
	return "", api.BadRequest("container "+requested+" not found on pod "+pod.Name, "")
}

func (s *Server) runExec(ctx context.Context, sc *scoped, pod *corev1.Pod, container string, command []string) execResponse {
	return s.runExecTo(ctx, sc, pod, container, command,
		newBoundedBuffer(maxExecOutput), newBoundedBuffer(maxExecOutput))
}

func (s *Server) runExecTo(ctx context.Context, sc *scoped, pod *corev1.Pod, container string, command []string,
	stdout, stderr *syncBuffer) execResponse {
	if container == "" && len(pod.Spec.Containers) > 0 {
		container = pod.Spec.Containers[0].Name
	}

	runErr := s.streamExec(ctx, sc, pod, container, command,
		remotecommand.StreamOptions{Stdout: stdout, Stderr: stderr})
	resp := execResponse{
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.Truncated() || stderr.Truncated(),
	}
	if runErr != nil {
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

func (s *Server) streamExec(ctx context.Context, sc *scoped, pod *corev1.Pod, container string,
	command []string, streams remotecommand.StreamOptions) error {
	cs := sc.streamCS
	if cs == nil {
		cs = sc.cs
	}
	if cs == nil {
		var err error
		cs, err = clientsetFor(sc.cfg)
		if err != nil {
			return FromAPI(err)
		}
	}
	execCfg := sc.streamCfg
	if execCfg == nil {
		execCfg = sc.cfg
	}
	opts := &corev1.PodExecOptions{
		Container: container,
		Command:   command,
		Stdin:     streams.Stdin != nil,
		Stdout:    streams.Stdout != nil,
		Stderr:    streams.Stderr != nil,
	}
	request := cs.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(pod.Namespace).
		Name(pod.Name).
		SubResource("exec").
		VersionedParams(opts, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(execCfg, http.MethodPost, request.URL())
	if err != nil {
		return &api.Error{Status: http.StatusBadGateway, Code: "EXEC_UNAVAILABLE",
			Message: "cannot reach pod exec endpoint"}
	}
	return executor.StreamWithContext(ctx, streams)
}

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
