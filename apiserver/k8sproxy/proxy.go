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

package k8sproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const writeBodyReadTimeout = 30 * time.Second

// ExistingObjectInfo reports whether a target resource already exists and its
// recorded kubeport.scclabs.dev/created-by annotation, enabling write-once
// immutability enforcement across PUT, PATCH, and Server-Side Apply.
type ExistingObjectInfo struct {
	Exists    bool
	CreatedBy string
}

// Options configures the passthrough handler.
type Options struct {
	BaseConfig             *rest.Config
	Authenticate           func(*http.Request) (*identity.Principal, error)
	RequireNamespaceExists func(ctx context.Context, cluster, ns string) error
	LookupExisting         func(ctx context.Context, info *PathInfo) (ExistingObjectInfo, bool)
	EnableImpersonation    bool
	ClusterName            string
	DefaultTimeout         time.Duration
	MaxBodyBytes           int64
	MaxResponseBytes       int64
	PathPrefix             string
	Log                    *slog.Logger
}

// Handler proxies whitelisted Kubernetes resource requests, isolating unary
// CRUD/LIST traffic from long-lived watch streams onto separate transports so
// hundreds of watches cannot starve unary requests via HTTP/2 stream limits.
type Handler struct {
	opts        Options
	unaryClient *http.Client
	watchClient *http.Client
}

// New builds a passthrough handler.
func New(opts *Options) (*Handler, error) {
	if opts == nil || opts.BaseConfig == nil {
		return nil, errors.New("k8sproxy: BaseConfig is required")
	}
	if opts.Authenticate == nil {
		return nil, errors.New("k8sproxy: Authenticate is required")
	}
	if opts.PathPrefix == "" {
		opts.PathPrefix = "/v1/k8s"
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = 60 * time.Second
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 8 << 20
	}
	if opts.MaxResponseBytes <= 0 {
		opts.MaxResponseBytes = 64 << 20
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	unaryTransport, err := rest.TransportFor(rest.CopyConfig(opts.BaseConfig))
	if err != nil {
		return nil, fmt.Errorf("k8sproxy: build unary transport: %w", err)
	}
	watchTransport, err := rest.TransportFor(rest.CopyConfig(opts.BaseConfig))
	if err != nil {
		return nil, fmt.Errorf("k8sproxy: build watch transport: %w", err)
	}
	return &Handler{
		opts:        *opts,
		unaryClient: &http.Client{Transport: unaryTransport},
		watchClient: &http.Client{Transport: watchTransport},
	}, nil
}

// ServeHTTP handles raw Kubernetes paths mounted at PathPrefix (/v1/k8s/...).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if apiErr := validateRequestPath(r); apiErr != nil {
		writeErr(w, apiErr)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, h.opts.PathPrefix)
	if path == r.URL.Path {
		writeErr(w, api.NotFound("no such endpoint: "+r.URL.Path, "Kubernetes passthrough is mounted at "+h.opts.PathPrefix+"/..."))
		return
	}
	info, err := ParsePath(path)
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "use /v1/k8s/apis/{group}/{version}/namespaces/{namespace}/{resource}"))
		return
	}
	h.serveInfo(w, r, &info, false)
}

// ServeAggregated handles concise REST aggregation paths under /v1.
func (h *Handler) ServeAggregated(w http.ResponseWriter, r *http.Request) {
	if apiErr := validateRequestPath(r); apiErr != nil {
		writeErr(w, apiErr)
		return
	}
	info, err := ParseAggregatedPath(r.URL.Path)
	if err != nil {
		if errors.Is(err, ErrUnknownResource) {
			writeErr(w, api.NotFound("no such resource: "+r.URL.Path, "check GET /v1/openapi.json for supported resources"))
			return
		}
		writeErr(w, api.BadRequest(err.Error(), "use /v1/namespaces/{namespace}/{resource} or /v1/{resource}"))
		return
	}
	h.serveInfo(w, r, &info, true)
}

func (h *Handler) serveInfo(w http.ResponseWriter, r *http.Request, info *PathInfo, fillGVK bool) {
	p, err := h.opts.Authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "provide a valid Bearer token (kubeconfig SA token, API key, or delegated JWT)"))
		return
	}
	if p.HasRestrictedScopes() {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is restricted to data-plane scopes", ""))
		return
	}
	if apiErr := Validate(info, r.Method, p); apiErr != nil {
		writeErr(w, apiErr)
		return
	}
	if info.Namespace != "" && h.opts.RequireNamespaceExists != nil {
		if nsErr := h.opts.RequireNamespaceExists(r.Context(), h.opts.ClusterName, info.Namespace); nsErr != nil {
			var ae *api.Error
			if errors.As(nsErr, &ae) {
				writeErr(w, ae)
			} else {
				writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: "verify namespace existence failed", Retryable: true})
			}
			return
		}
	}

	cleanQuery, watch, includeManaged, qErr := sanitizeUpstreamQuery(r.Method, r.URL.Query(), p)
	if qErr != nil {
		writeErr(w, qErr)
		return
	}

	rule, _ := Lookup(info.Group, info.Version, info.Resource)
	body, contentType, apiErr := h.readWriteBody(w, r, info, &rule, p, fillGVK)
	if apiErr != nil {
		writeErr(w, apiErr)
		return
	}

	target := strings.TrimRight(h.opts.BaseConfig.Host, "/") + info.UpstreamPath()
	if encoded := cleanQuery.Encode(); encoded != "" {
		target += "?" + encoded
	}

	ctx := r.Context()
	if !watch {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.opts.DefaultTimeout)
		defer cancel()
	}

	upReq, err := http.NewRequestWithContext(ctx, r.Method, target, bytes.NewReader(body))
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: "build upstream request failed"})
		return
	}
	if accept := r.Header.Get("Accept"); accept != "" {
		upReq.Header.Set("Accept", accept)
	}
	if contentType != "" {
		upReq.Header.Set("Content-Type", contentType)
	}
	upReq.Header.Set("User-Agent", "kubeport-gateway")
	h.setImpersonation(upReq, p, info.Namespace)

	h.opts.Log.Debug("k8sproxy request",
		"requestId", middleware.GetReqID(r.Context()),
		"method", r.Method,
		"group", info.Group,
		"version", info.Version,
		"resource", info.Resource,
		"namespace", info.Namespace,
		"name", info.Name,
		"subresource", info.Subresource,
		"caller", p.QualifiedUser(),
		"watch", watch,
	)

	client := h.unaryClient
	if watch {
		client = h.watchClient
	}
	resp, err := client.Do(upReq)
	if err != nil {
		h.opts.Log.Warn("k8sproxy upstream error", "method", r.Method, "resource", info.Resource, "err", err)
		writeErr(w, &api.Error{
			Status:    http.StatusBadGateway,
			Code:      api.CodeClusterError,
			Message:   "kubernetes upstream request failed",
			Retryable: true,
		})
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if !watch && resp.StatusCode >= http.StatusBadRequest {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if mapped, ok := normalizeUpstreamStatus(resp.StatusCode, rawErr); ok {
			writeErr(w, mapped)
			return
		}
		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(rawErr)
		return
	}

	isJSON := isJSONContentType(resp.Header.Get("Content-Type"))
	sanitize := !includeManaged && isJSON
	if watch {
		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		if sanitize {
			flushSanitizedWatch(w, resp.Body, true)
			return
		}
		flushCopy(w, resp.Body)
		return
	}

	// Enforce MaxResponseBytes on ALL non-watch responses (including ?includeManagedFields=true
	// and non-JSON media types) so callers cannot trigger unbounded response streaming.
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, h.opts.MaxResponseBytes+1))
	if err != nil {
		h.opts.Log.Warn("k8sproxy read upstream response failed", "resource", info.Resource, "err", err)
		writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: "read upstream response failed", Retryable: true})
		return
	}
	if int64(len(rawResp)) > h.opts.MaxResponseBytes {
		writeErr(w, &api.Error{
			Status:  http.StatusBadGateway,
			Code:    api.CodeClusterError,
			Message: fmt.Sprintf("upstream response exceeds %d bytes", h.opts.MaxResponseBytes),
			Hint:    "paginate with ?limit=500&continue=<token> or narrow with labelSelector",
		})
		return
	}
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if sanitize {
		_, _ = w.Write(sanitizeJSONBody(rawResp))
		return
	}
	_, _ = w.Write(rawResp)
}

func sanitizeUpstreamQuery(method string, q url.Values, p *identity.Principal) (out url.Values, watch, includeManaged bool, apiErr *api.Error) {
	if rawInc := q.Get("includeManagedFields"); rawInc != "" {
		b, err := strconv.ParseBool(rawInc)
		if err != nil {
			return nil, false, false, api.BadRequest("invalid includeManagedFields parameter", "use true or false")
		}
		includeManaged = b
	}
	if rawWatch := q.Get("watch"); rawWatch != "" {
		b, err := strconv.ParseBool(rawWatch)
		if err != nil {
			return nil, false, false, api.BadRequest("invalid watch query parameter", "use true or false")
		}
		if b && method != http.MethodGet {
			return nil, false, false, api.BadRequest("watch=true is only supported on GET requests", "")
		}
		watch = b
	}

	out = url.Values{}
	copyAllowed := func(keys ...string) {
		for _, k := range keys {
			if vals, ok := q[k]; ok {
				out[k] = vals
			}
		}
	}
	switch method {
	case http.MethodGet, http.MethodHead:
		if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
			n, err := strconv.Atoi(rawLim)
			if err != nil || n <= 0 || n > 10000 {
				return nil, false, false, api.BadRequest("invalid limit parameter", "pass an integer between 1 and 10000")
			}
			out.Set("limit", strconv.Itoa(n))
		}
		if rawTimeout := strings.TrimSpace(q.Get("timeoutSeconds")); rawTimeout != "" {
			n, err := strconv.Atoi(rawTimeout)
			if err != nil || n <= 0 || n > 3600 {
				return nil, false, false, api.BadRequest("invalid timeoutSeconds parameter", "pass an integer between 1 and 3600")
			}
			out.Set("timeoutSeconds", strconv.Itoa(n))
		}
		copyAllowed("continue", "labelSelector", "fieldSelector",
			"resourceVersion", "resourceVersionMatch",
			"allowWatchBookmarks", "sendInitialEvents", "pretty")
		if watch {
			out.Set("watch", "true")
		}
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		copyAllowed("dryRun", "fieldManager", "fieldValidation")
		if rawForce := q.Get("force"); rawForce != "" {
			b, err := strconv.ParseBool(rawForce)
			if err != nil {
				return nil, false, false, api.BadRequest("invalid force query parameter", "use true or false")
			}
			if b {
				out.Set("force", "true")
			}
		}
	case http.MethodDelete:
		copyAllowed("dryRun", "gracePeriodSeconds")
		if prop := strings.TrimSpace(q.Get("propagationPolicy")); prop != "" {
			switch prop {
			case "Background", "Foreground":
				out.Set("propagationPolicy", prop)
			case "Orphan":
				if !p.IsClusterAdmin() {
					return nil, false, false, api.Forbidden("propagationPolicy=Orphan requires cluster-admin scope", "use Background or Foreground")
				}
				out.Set("propagationPolicy", prop)
			default:
				return nil, false, false, api.BadRequest("invalid propagationPolicy "+prop, "use Background or Foreground")
			}
		}
	}
	return out, watch, includeManaged, nil
}

func (h *Handler) readWriteBody(w http.ResponseWriter, r *http.Request, info *PathInfo, rule *Rule, p *identity.Principal, fillGVK bool) (body []byte, contentType string, apiErr *api.Error) {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return nil, "", nil
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType == "" {
		return nil, "", &api.Error{
			Status:  http.StatusUnsupportedMediaType,
			Code:    api.CodeBadRequest,
			Message: "Content-Type is required for writes",
			Hint:    "use application/json, application/apply-patch+yaml, application/merge-patch+json or application/json-patch+json",
		}
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(writeBodyReadTimeout))
	defer func() { _ = http.NewResponseController(w).SetReadDeadline(time.Time{}) }()

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.opts.MaxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, "", &api.Error{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    api.CodeBadRequest,
				Message: fmt.Sprintf("request body exceeds %d bytes", h.opts.MaxBodyBytes),
			}
		}
		return nil, "", api.BadRequest("read request body: "+err.Error(), "")
	}

	var existing ExistingObjectInfo
	var existingKnown bool
	if (r.Method == http.MethodPut || r.Method == http.MethodPatch) && info.Name != "" && h.opts.LookupExisting != nil {
		existing, existingKnown = h.opts.LookupExisting(r.Context(), info)
	}

	stamped, auditErr := stampAudit(raw, mediaType, r.Method, p, info, rule, fillGVK, existing, existingKnown)
	if auditErr != nil {
		return nil, "", auditErr
	}
	return stamped, mediaType, nil
}

func stampAudit(
	raw []byte,
	mediaType, method string,
	p *identity.Principal,
	info *PathInfo,
	rule *Rule,
	fillGVK bool,
	existing ExistingObjectInfo,
	existingKnown bool,
) ([]byte, *api.Error) {
	caller := p.QualifiedUser()
	switch mediaType {
	case "application/json", "application/apply-patch+yaml", "application/merge-patch+json":
	case "application/strategic-merge-patch+json":
		if method != http.MethodPatch {
			return nil, &api.Error{
				Status:  http.StatusUnsupportedMediaType,
				Code:    api.CodeBadRequest,
				Message: mediaType + " is only valid for PATCH requests",
			}
		}
	case "application/json-patch+json":
		if method != http.MethodPatch {
			return nil, &api.Error{
				Status:  http.StatusUnsupportedMediaType,
				Code:    api.CodeBadRequest,
				Message: "application/json-patch+json is only valid for PATCH requests",
			}
		}
		return validateJSONPatch(raw)
	default:
		return nil, &api.Error{
			Status:  http.StatusUnsupportedMediaType,
			Code:    api.CodeBadRequest,
			Message: "unsupported Content-Type " + mediaType,
			Hint:    "use application/json, application/apply-patch+yaml, application/merge-patch+json or application/json-patch+json",
		}
	}

	// Fast path: skip YAMLToJSON double conversion when Content-Type is already JSON.
	jsonBody := raw
	if mediaType == "application/apply-patch+yaml" {
		var err error
		jsonBody, err = yaml.YAMLToJSON(raw)
		if err != nil {
			return nil, api.BadRequest("request body is not valid JSON/YAML: "+err.Error(), "")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(jsonBody))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, api.BadRequest("request body must be a JSON/YAML object", "")
	}

	if rule != nil && rule.Kind != "" {
		wantAPIVer := rule.APIVersion()
		if got, ok := obj["apiVersion"].(string); ok && got != "" && got != wantAPIVer {
			return nil, api.BadRequest("apiVersion "+got+" does not match route "+wantAPIVer, "")
		}
		if got, ok := obj["kind"].(string); ok && got != "" && got != rule.Kind {
			return nil, api.BadRequest("kind "+got+" does not match route "+rule.Kind, "")
		}
		if fillGVK && (method == http.MethodPost || method == http.MethodPut || mediaType == "application/apply-patch+yaml") {
			if got, _ := obj["apiVersion"].(string); got == "" {
				obj["apiVersion"] = wantAPIVer
			}
			if got, _ := obj["kind"].(string); got == "" {
				obj["kind"] = rule.Kind
			}
		}
	}

	rawMeta, hasMetaKey := obj["metadata"]
	if hasMetaKey && rawMeta == nil && method == http.MethodPatch {
		return nil, api.BadRequest("metadata cannot be set to null in PATCH", "")
	}
	meta, _ := rawMeta.(map[string]any)
	if meta != nil {
		if info.Namespace != "" {
			if ns, ok := meta["namespace"].(string); ok && ns != "" && ns != info.Namespace {
				return nil, api.BadRequest("metadata.namespace "+ns+" does not match path namespace "+info.Namespace, "")
			}
		}
		if info.Name != "" {
			if name, ok := meta["name"].(string); ok && name != "" && name != info.Name {
				return nil, api.BadRequest("metadata.name "+name+" does not match path name "+info.Name, "")
			}
		}
	}

	ensureAnnotations := func() map[string]any {
		if meta == nil {
			meta = map[string]any{}
			obj["metadata"] = meta
		}
		ann, _ := meta["annotations"].(map[string]any)
		if ann == nil {
			ann = map[string]any{}
			meta["annotations"] = ann
		}
		return ann
	}

	switch method {
	case http.MethodPost:
		// Write-once creation audit attribution (always overwrites caller-supplied value).
		ensureAnnotations()[wellknown.AnnotationCreatedBy] = caller

	case http.MethodPut, http.MethodPatch:
		// Enforce write-once immutability of kubeport.scclabs.dev/created-by across
		// PUT, Merge/Strategic-Merge Patch, and Server-Side Apply.
		var rawSupplied any
		var hasSupplied bool
		if meta != nil {
			if rawAnn, hasAnn := meta["annotations"]; hasAnn && rawAnn == nil && method == http.MethodPatch {
				return nil, api.BadRequest("metadata.annotations cannot be set to null in PATCH", "")
			}
			if ann, ok := meta["annotations"].(map[string]any); ok {
				rawSupplied, hasSupplied = ann[wellknown.AnnotationCreatedBy]
			}
		}
		if hasSupplied && rawSupplied == nil {
			return nil, api.BadRequest("annotation "+wellknown.AnnotationCreatedBy+" is immutable and cannot be deleted", "")
		}
		suppliedStr, _ := rawSupplied.(string)

		if existingKnown {
			if !existing.Exists {
				if mediaType == "application/apply-patch+yaml" {
					// SSA creating a brand-new object must stamp the authenticated creator.
					ensureAnnotations()[wellknown.AnnotationCreatedBy] = caller
				}
			} else {
				if hasSupplied && existing.CreatedBy != "" && suppliedStr != existing.CreatedBy {
					return nil, api.BadRequest("annotation "+wellknown.AnnotationCreatedBy+" is immutable", "")
				}
				if hasSupplied && existing.CreatedBy == "" && suppliedStr != caller && !p.IsClusterAdmin() {
					return nil, api.BadRequest("annotation "+wellknown.AnnotationCreatedBy+" cannot be forged", "")
				}
				if method == http.MethodPut && existing.CreatedBy != "" && !hasSupplied {
					ensureAnnotations()[wellknown.AnnotationCreatedBy] = existing.CreatedBy
				}
			}
		} else if hasSupplied && !p.IsClusterAdmin() && suppliedStr != caller {
			return nil, api.BadRequest("annotation "+wellknown.AnnotationCreatedBy+" is immutable", "")
		}
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return nil, api.BadRequest("re-encode request body: "+err.Error(), "")
	}
	return out, nil
}

func normalizeUpstreamStatus(statusCode int, raw []byte) (*api.Error, bool) {
	var st struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
		Code    int    `json:"code"`
	}
	if err := json.Unmarshal(raw, &st); err != nil || st.Kind != "Status" {
		return nil, false //nolint:nilerr // Non-Status upstream bodies intentionally fall back to raw passthrough.
	}
	msg := st.Message
	if msg == "" {
		msg = http.StatusText(statusCode)
	}
	switch st.Reason {
	case "NotFound":
		return &api.Error{Status: statusCode, Code: api.CodeNotFound, Message: msg}, true
	case "AlreadyExists":
		return &api.Error{Status: statusCode, Code: api.CodeAlreadyExists, Message: msg}, true
	case "Conflict":
		return &api.Error{Status: statusCode, Code: api.CodeConflict, Message: msg, Retryable: true}, true
	case "Invalid":
		return &api.Error{Status: statusCode, Code: api.CodeInvalid, Message: msg}, true
	case "BadRequest":
		return &api.Error{Status: statusCode, Code: api.CodeBadRequest, Message: msg}, true
	case "Forbidden":
		return &api.Error{Status: statusCode, Code: api.CodeForbidden, Message: msg}, true
	case "Unauthorized":
		return &api.Error{Status: statusCode, Code: api.CodeUnauthenticated, Message: msg}, true
	case "Timeout", "ServerTimeout", "TooManyRequests", "ServiceUnavailable":
		return &api.Error{Status: statusCode, Code: api.CodeClusterBusy, Message: msg, Retryable: true}, true
	default:
		if statusCode >= http.StatusInternalServerError {
			return &api.Error{Status: statusCode, Code: api.CodeClusterError, Message: msg, Retryable: true}, true
		}
		return &api.Error{Status: statusCode, Code: api.CodeBadRequest, Message: msg}, true
	}
}

func unescapeJSONPointerSegment(seg string) string {
	seg = strings.ReplaceAll(seg, "~1", "/")
	return strings.ReplaceAll(seg, "~0", "~")
}

func isProtectedAuditJSONPatchPath(opName, rawPath string, value any) bool {
	trimmed := strings.TrimPrefix(rawPath, "/")
	segs := strings.Split(trimmed, "/")
	for i := range segs {
		segs[i] = unescapeJSONPointerSegment(segs[i])
	}
	if len(segs) >= 3 && segs[0] == "metadata" && segs[1] == "annotations" && segs[2] == wellknown.AnnotationCreatedBy {
		return true
	}
	if len(segs) == 2 && segs[0] == "metadata" && segs[1] == "annotations" {
		if opName == "remove" {
			return true
		}
		if m, ok := value.(map[string]any); ok {
			if _, touches := m[wellknown.AnnotationCreatedBy]; touches {
				return true
			}
		}
	}
	if len(segs) == 1 && segs[0] == "metadata" && opName == "remove" {
		return true
	}
	return false
}

func validateJSONPatch(raw []byte) ([]byte, *api.Error) {
	var ops []map[string]any
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, api.BadRequest("JSON Patch body must be a JSON array of patch operations: "+err.Error(), "")
	}
	for i, op := range ops {
		opName, ok := op["op"].(string)
		if !ok {
			return nil, api.BadRequest(fmt.Sprintf("JSON Patch operation %d is missing string field \"op\"", i), "")
		}
		p, ok := op["path"].(string)
		if !ok {
			return nil, api.BadRequest(fmt.Sprintf("JSON Patch operation %d is missing string field \"path\"", i), "")
		}
		if isProtectedAuditJSONPatchPath(opName, p, op["value"]) {
			return nil, api.BadRequest("annotation "+wellknown.AnnotationCreatedBy+" is immutable and cannot be modified via JSON Patch", "")
		}
	}
	return raw, nil
}

func (h *Handler) setImpersonation(req *http.Request, p *identity.Principal, ns string) {
	if !h.opts.EnableImpersonation {
		return
	}
	cfg := auth.ForPrincipal(h.opts.BaseConfig, p, ns, true)
	if cfg.Impersonate.UserName == "" {
		return
	}
	req.Header.Set("Impersonate-User", cfg.Impersonate.UserName)
	for _, group := range cfg.Impersonate.Groups {
		req.Header.Add("Impersonate-Group", group)
	}
}

func copyResponseHeaders(dst, src http.Header) {
	for k, values := range src {
		if hopByHopHeader(k) {
			continue
		}
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

func hopByHopHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	}
	return false
}

var streamBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32<<10)
		return &buf
	},
}

func flushCopy(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	bufPtr := streamBufPool.Get().(*[]byte)
	defer streamBufPool.Put(bufPtr)
	buf := *bufPtr
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func writeErr(w http.ResponseWriter, e *api.Error) {
	api.WriteErr(w, e, nil)
}

func validateRequestPath(r *http.Request) *api.Error {
	if r == nil || r.URL == nil {
		return api.BadRequest("empty request URL", "")
	}
	for _, raw := range []string{r.URL.RawPath, requestURIPath(r.RequestURI)} {
		if raw == "" {
			continue
		}
		if strings.ContainsRune(raw, '%') {
			return api.BadRequest("percent-encoded characters are not allowed in kubernetes resource paths", "")
		}
		if hasUnsafePathBytes(raw) {
			return api.BadRequest("unsafe characters in kubernetes resource path", "")
		}
	}
	if hasUnsafePathBytes(r.URL.Path) {
		return api.BadRequest("unsafe characters in kubernetes resource path", "")
	}
	return nil
}

func requestURIPath(uri string) string {
	if uri == "" {
		return ""
	}
	if i := strings.IndexAny(uri, "?#"); i >= 0 {
		return uri[:i]
	}
	return uri
}

func hasUnsafePathBytes(p string) bool {
	if strings.Contains(p, "..") {
		return true
	}
	for i := range len(p) {
		b := p[i]
		if b <= 0x20 || b == 0x7f {
			return true
		}
		switch b {
		case '\\', '?', '#', '%', ';':
			return true
		}
	}
	return false
}
