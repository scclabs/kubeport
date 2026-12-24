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

// Options configures the passthrough handler.
type Options struct {
	// BaseConfig is the gateway's own Kubernetes REST config. Requests use this
	// identity unless EnableImpersonation applies a namespace-scoped caller.
	BaseConfig *rest.Config
	// Authenticate resolves the kubeport Principal, exactly as the Domain API does.
	Authenticate func(*http.Request) (*identity.Principal, error)
	// RequireNamespaceExists optionally rejects requests targeting a non-existent
	// namespace before forwarding them upstream.
	RequireNamespaceExists func(ctx context.Context, cluster, ns string) error
	// EnableImpersonation forwards Kubernetes User Impersonation for
	// namespace-restricted callers, matching the Domain API behavior.
	EnableImpersonation bool
	// ClusterName rejects requests that explicitly target another cluster.
	ClusterName string
	// DefaultTimeout bounds non-watch requests. Watches are unbounded and follow
	// the client's request context.
	DefaultTimeout time.Duration
	// MaxBodyBytes caps write payloads (default 8 MiB).
	MaxBodyBytes int64
	// MaxResponseBytes caps buffered (non-watch) upstream JSON responses the
	// gateway decodes for sanitizing (default 64 MiB). Larger lists
	// must paginate with ?limit=&continue=.
	MaxResponseBytes int64
	// PathPrefix is the gateway mount point (default /v1/k8s).
	PathPrefix string
	// Log records passthrough decisions.
	Log *slog.Logger
}

// Handler proxies whitelisted Kubernetes resource requests.
type Handler struct {
	opts   Options
	client *http.Client
}

// New builds a passthrough handler. It performs the one-time transport setup and
// no request I/O.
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
	transport, err := rest.TransportFor(rest.CopyConfig(opts.BaseConfig))
	if err != nil {
		return nil, fmt.Errorf("k8sproxy: build transport: %w", err)
	}
	// No client timeout: watch responses stay open for as long as the client
	// keeps the request. Non-watch calls get a context deadline in ServeHTTP.
	return &Handler{opts: *opts, client: &http.Client{Transport: transport}}, nil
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

// ServeAggregated handles concise REST aggregation paths:
//   - /v1/namespaces/{namespace}/{resource}[/{name}[/{subresource}]]
//   - /v1/{resource}[/{name}[/{subresource}]]
//
// It resolves the plural resource against the passthrough rule table,
// auto-fills omitted apiVersion/kind on POST/PUT, and forwards the native
// Kubernetes payload without field translation.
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
	if cluster := firstNonEmpty(r.Header.Get(api.HeaderCluster), r.URL.Query().Get("cluster")); cluster != "" && h.opts.ClusterName != "" && cluster != h.opts.ClusterName {
		writeErr(w, api.NotFound("cluster "+cluster+" not found", "omit ?cluster or target "+h.opts.ClusterName))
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
				writeErr(w, api.NotFound(nsErr.Error(), ""))
			}
			return
		}
	}

	rule, _ := Lookup(info.Group, info.Version, info.Resource)
	body, contentType, apiErr := h.readWriteBody(w, r, info, &rule, p, fillGVK)
	if apiErr != nil {
		writeErr(w, apiErr)
		return
	}

	query := r.URL.Query()
	query.Del("cluster")
	query.Del("raw")
	includeManaged := query.Get("includeManagedFields") == "true" || query.Get("includeManagedFields") == "1"
	query.Del("includeManagedFields")
	watch := query.Get("watch") == "true" || query.Get("watch") == "1"
	target := strings.TrimRight(h.opts.BaseConfig.Host, "/") + info.UpstreamPath()
	if encoded := query.Encode(); encoded != "" {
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
		writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: "build upstream request: " + err.Error()})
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

	h.opts.Log.Info("k8sproxy request",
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

	resp, err := h.client.Do(upReq)
	if err != nil {
		writeErr(w, &api.Error{
			Status:  http.StatusBadGateway,
			Code:    api.CodeClusterError,
			Message: "kubernetes upstream request failed: " + err.Error(),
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
		if sanitize {
			flushSanitizedWatch(w, resp.Body, true, nil)
			return
		}
		flushCopy(w, resp.Body)
		return
	}
	if sanitize {
		rawResp, err := io.ReadAll(io.LimitReader(resp.Body, h.opts.MaxResponseBytes+1))
		if err != nil {
			writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: "read upstream response: " + err.Error(), Retryable: true})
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
		_, _ = w.Write(sanitizeJSONBody(rawResp))
		return
	}
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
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
	stamped, auditErr := stampAudit(raw, mediaType, r.Method, p, info, rule, fillGVK)
	if auditErr != nil {
		return nil, "", auditErr
	}
	return stamped, mediaType, nil
}

// stampAudit validates the body against the path, fills omitted apiVersion/kind
// on concise aggregated POST/PUT requests, and stamps the creator annotation on
// POST (create). On PUT/PATCH updates it intentionally leaves created-by
// untouched so partial patches never overwrite the original creator.
func stampAudit(raw []byte, mediaType, method string, p *identity.Principal, info *PathInfo, rule *Rule, fillGVK bool) ([]byte, *api.Error) {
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
	jsonBody, err := yaml.YAMLToJSON(raw)
	if err != nil {
		return nil, api.BadRequest("request body is not valid JSON/YAML: "+err.Error(), "")
	}
	var obj map[string]any
	if err := json.Unmarshal(jsonBody, &obj); err != nil || obj == nil {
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

	meta, _ := obj["metadata"].(map[string]any)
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

	if method == http.MethodPost {
		if meta == nil {
			meta = map[string]any{}
			obj["metadata"] = meta
		}
		ann, _ := meta["annotations"].(map[string]any)
		if ann == nil {
			ann = map[string]any{}
			meta["annotations"] = ann
		}
		ann[wellknown.AnnotationCreatedBy] = caller
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return nil, api.BadRequest("re-encode request body: "+err.Error(), "")
	}
	return out, nil
}

// normalizeUpstreamStatus converts a Kubernetes Status error payload returned
// by kube-apiserver into kubeport's unified *api.Error envelope while keeping
// the HTTP status code intact. Non-Status bodies return (nil, false) to pass through.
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

func validateJSONPatch(raw []byte) ([]byte, *api.Error) {
	var ops []map[string]any
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, api.BadRequest("JSON Patch body must be a JSON array of patch operations: "+err.Error(), "")
	}
	for i, op := range ops {
		if _, ok := op["op"].(string); !ok {
			return nil, api.BadRequest(fmt.Sprintf("JSON Patch operation %d is missing string field \"op\"", i), "")
		}
		if _, ok := op["path"].(string); !ok {
			return nil, api.BadRequest(fmt.Sprintf("JSON Patch operation %d is missing string field \"path\"", i), "")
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
			// The body is streamed; let net/http choose framing.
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

// flushCopy streams an upstream watch response without buffering it.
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
