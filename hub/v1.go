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

package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/hub/sts"
	hubsync "github.com/scclabs/kubeport/hub/sync"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const (
	// headerStandardIdemKey is the Google AIP / IETF standard idempotency header.
	headerStandardIdemKey = "Idempotency-Key"
	idempotencyTTL        = 24 * time.Hour
)

// jwks answers GET /.well-known/jwks.json with the Hub's public Ed25519 key set.
// Public by design so spoke data-plane gateways verify STS JWTs offline.
func (h *Hub) jwks(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, h.sts.JWKS())
}

// stsToken answers POST /v1/sts/token, minting a short-lived Ed25519 JWT
// strictly bounded to the caller's authorized cluster and workspace scope.
func (h *Hub) stsToken(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Audience   string `json:"audience"`
		Cluster    string `json:"cluster"`
		Workspace  string `json:"workspace"`
		Scope      string `json:"scope"`
		Resource   string `json:"resource"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeErr(w, api.BadRequest("read request body: "+err.Error(), ""))
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(w, api.BadRequest("invalid json body: "+err.Error(), ""))
				return
			}
		}
	}
	if body.Cluster == "" {
		body.Cluster = r.Header.Get(api.HeaderCluster)
	}
	if body.Cluster == "" && h.isStandalone() {
		body.Cluster = h.cfg.ClusterName
	}
	if body.Cluster == "" && len(p.Clusters) == 1 {
		body.Cluster = p.Clusters[0]
	}
	if body.Workspace == "" {
		body.Workspace = r.Header.Get(api.HeaderWorkspace)
	}
	body.Workspace = resolveWorkspace(p, body.Workspace)
	// A scoped principal must never be minted an unscoped JWT by omitting
	// cluster or workspace when it holds multiple allowed targets.
	if len(p.Clusters) > 0 && body.Cluster == "" {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "CLUSTER_REQUIRED",
			Message: "cluster is required for a cluster-scoped credential",
			Hint:    "specify cluster in the request body or X-Kubeport-Cluster header",
		})
		return
	}
	if len(p.Workspaces) > 0 && body.Workspace == "" {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for a workspace-scoped credential",
			Hint:    "specify workspace in the request body or X-Kubeport-Workspace header",
		})
		return
	}
	if err := p.Authorize(body.Cluster, body.Workspace); err != nil {
		writeErr(w, api.Forbidden(err.Error(), "requested cluster or workspace exceeds caller scope"))
		return
	}
	if h.isStandalone() {
		if _, err := h.localRemote(body.Cluster); err != nil {
			writeErr(w, err)
			return
		}
	}

	var ttl time.Duration
	if body.TTLSeconds > 0 {
		ttl = time.Duration(body.TTLSeconds) * time.Second
	}
	resp, err := h.sts.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  body.Audience,
		Workspace: body.Workspace,
		Cluster:   body.Cluster,
		Scope:     body.Scope,
		Resource:  body.Resource,
		TTL:       ttl,
	})
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// v1WorkspaceMetering answers GET /v1/workspaces/{workspace}/metering.
func (h *Hub) v1WorkspaceMetering(w http.ResponseWriter, r *http.Request) {
	ws := chi.URLParam(r, "workspace")
	if ws != "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	h.metering(w, r)
}

// v1WorkspaceWorkloads answers GET /v1/workspaces/{workspace}/workloads with
// cursor-paginated desired/observed/archived workloads from the Hub Store.
func (h *Hub) v1WorkspaceWorkloads(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ws := chi.URLParam(r, "workspace")
	if err := p.Authorize(r.URL.Query().Get("cluster"), ws); err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}
	q := r.URL.Query()
	pageSize := 50
	if raw := q.Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			pageSize = n
		}
	}
	page, err := h.store.ListWorkloads(r.Context(), &store.WorkloadFilter{
		Workspace: ws,
		Cluster:   q.Get("cluster"),
		Kind:      q.Get("kind"),
		Phase:     q.Get("phase"),
		PageSize:  pageSize,
		PageToken: q.Get("page_token"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// v1WorkspaceCollection serves canonical Google AIP workspace-scoped REST paths:
//
//	/v1/workspaces/{workspace}/{collection}[/{name}[:action]]
func (h *Hub) v1WorkspaceCollection(w http.ResponseWriter, r *http.Request) {
	ws := chi.URLParam(r, "workspace")
	if ws != "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	collection := chi.URLParam(r, "collection")
	tail := chi.URLParam(r, "*")
	if isStreamingAction(tail) {
		h.serveKindByPath(w, r, collection, tail)
		return
	}
	h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		h.serveKindByPath(rw, req, collection, tail)
	})
}

// v1Collection serves canonical Google AIP top-level collection REST paths:
//
//	/v1/{collection}[/{name}[:action]]
func (h *Hub) v1Collection(w http.ResponseWriter, r *http.Request) {
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	if ws := r.URL.Query().Get("workspace"); ws != "" && r.Header.Get(api.HeaderWorkspace) == "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	collection := chi.URLParam(r, "collection")
	tail := chi.URLParam(r, "*")
	if isStreamingAction(tail) {
		h.serveKindByPath(w, r, collection, tail)
		return
	}
	h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		h.serveKindByPath(rw, req, collection, tail)
	})
}

// isStreamingAction reports whether the path tail addresses an action whose
// body or response must not be buffered through the JSON idempotency cache.
func isStreamingAction(tail string) bool {
	tail = strings.Trim(tail, "/")
	return strings.HasSuffix(tail, ":upload") || strings.HasSuffix(tail, ":exec")
}

// responseCapture buffers a small JSON handler response without pulling
// net/http/httptest into production binaries.
type responseCapture struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func newResponseCapture() *responseCapture {
	return &responseCapture{header: make(http.Header)}
}

func (c *responseCapture) Header() http.Header { return c.header }

func (c *responseCapture) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
}

func (c *responseCapture) Write(p []byte) (int, error) {
	if c.code == 0 {
		c.code = http.StatusOK
	}
	return c.body.Write(p)
}

// withIdempotency enforces 24-hour Idempotency-Key replay and conflict
// detection on mutating /v1 REST requests.
//
// Authentication runs BEFORE any cache lookup, and the cache scope includes the
// caller principal, target cluster, and target workspace so one tenant (or an
// unauthenticated caller) can never replay or probe another tenant's response.
func (h *Hub) withIdempotency(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	idemKey := strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerIdemKey))
	}
	if idemKey == "" || (r.Method != http.MethodPost && r.Method != http.MethodPatch && r.Method != http.MethodPut) {
		next(w, r)
		return
	}
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	// Propagate into X-Kubeport-Idempotency-Key so downstream handlers see it too.
	if r.Header.Get(headerIdemKey) == "" {
		r.Header.Set(headerIdemKey, idemKey)
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		writeErr(w, api.BadRequest("read body: "+err.Error(), ""))
		return
	}
	if len(rawBody) > maxBody {
		writeErr(w, &api.Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", maxBody),
		})
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	sum := sha256.Sum256(rawBody)
	reqHash := hex.EncodeToString(sum[:])

	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	ws := resolveWorkspace(p, r.Header.Get(api.HeaderWorkspace))
	if ws == "" {
		ws = resolveWorkspace(p, r.URL.Query().Get("workspace"))
	}
	scope := p.QualifiedUser() + "|" + cluster + "|" + ws + "|" + r.Method + ":" + r.URL.Path

	now := time.Now().UTC()
	if existing, err := h.store.GetIdempotency(r.Context(), scope, idemKey, now); err == nil {
		if existing.RequestHash != reqHash {
			writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    "IDEMPOTENCY_CONFLICT",
				Message: "Idempotency-Key was already used with a different request payload",
				Hint:    "generate a fresh Idempotency-Key for a different request",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Idempotency-Replayed", "true")
		w.WriteHeader(existing.StatusCode)
		_, _ = w.Write(existing.ResponseBody)
		return
	}

	rec := newResponseCapture()
	next(rec, r)
	for k, vals := range rec.Header() {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	status := rec.code
	if status == 0 {
		status = http.StatusOK
	}
	respBytes := rec.body.Bytes()
	if status >= 200 && status < 300 {
		_ = h.store.SaveIdempotency(r.Context(), &store.IdempotencyRecord{
			Scope:        scope,
			Key:          idemKey,
			RequestHash:  reqHash,
			StatusCode:   status,
			ResponseBody: respBytes,
			ExpiresAt:    now.Add(idempotencyTTL),
		})
	}
	w.WriteHeader(status)
	_, _ = w.Write(respBytes)
}

// hubSpokeApplier adapts Hub's spoke cluster pool to hub/sync.SpokeApplier.
type hubSpokeApplier struct {
	h *Hub
}

func (a hubSpokeApplier) ApplyWorkload(ctx context.Context, rec *store.WorkloadRecord) (*hubsync.ObservedState, error) {
	found, err := kinds.LookupKind(rec.Kind)
	if err != nil {
		return nil, fmt.Errorf("lookup kind %s: %w", rec.Kind, err)
	}
	rm, err := a.h.dial(ctx, rec.Cluster)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(rm.config)
	if err != nil {
		return nil, err
	}
	res := dyn.Resource(kinds.GVR(&found))
	var target dynamic.ResourceInterface = res
	ns := ""
	if found.Namespaced {
		ns = wellknown.WorkspaceNamespace(rec.Workspace)
		target = res.Namespace(ns)
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	if len(rec.SpecJSON) > 0 {
		var spec map[string]any
		if err := json.Unmarshal(rec.SpecJSON, &spec); err != nil {
			return nil, fmt.Errorf("decode spec: %w", err)
		}
		obj.Object["spec"] = spec
	}
	obj.SetAPIVersion(found.Group + "/" + found.Version)
	obj.SetKind(found.Kind)
	obj.SetName(rec.Name)
	if ns != "" {
		obj.SetNamespace(ns)
	}

	var live *unstructured.Unstructured
	cur, err := target.Get(ctx, rec.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		live, err = target.Create(ctx, obj, metav1.CreateOptions{})
	case err == nil:
		if spec, ok := obj.Object["spec"]; ok {
			cur.Object["spec"] = spec
		}
		live, err = target.Update(ctx, cur, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, err
	}
	phase, _, _ := unstructured.NestedString(live.Object, "status", "phase")
	var statusRaw json.RawMessage
	if st, ok := live.Object["status"]; ok {
		statusRaw, _ = json.Marshal(st)
	}
	return &hubsync.ObservedState{Phase: phase, StatusJSON: statusRaw}, nil
}

func (a hubSpokeApplier) DeleteWorkload(ctx context.Context, rec *store.WorkloadRecord) error {
	found, err := kinds.LookupKind(rec.Kind)
	if err != nil {
		return err
	}
	rm, err := a.h.dial(ctx, rec.Cluster)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(rm.config)
	if err != nil {
		return err
	}
	res := dyn.Resource(kinds.GVR(&found))
	var target dynamic.ResourceInterface = res
	if found.Namespaced {
		target = res.Namespace(wellknown.WorkspaceNamespace(rec.Workspace))
	}
	err = target.Delete(ctx, rec.Name, metav1.DeleteOptions{})
	if errors.Is(err, nil) || apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
