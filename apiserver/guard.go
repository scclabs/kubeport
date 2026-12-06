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
	"container/list"
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"golang.org/x/time/rate"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

// RateLimitDefaults is the gateway-wide per-caller budget. Keys may override
// any field with identity.Principal.RateLimit. Zero disables that limit.
type RateLimitDefaults struct {
	QPS        float64
	Burst      int
	MaxStreams int
}

type principalCtxKey struct{}

// guard is the /v1 caller middleware: it authenticates once per request
// (stashing the Principal for handlers), enforces per-caller token-bucket and
// concurrent-stream limits so one external tenant cannot starve the shared
// Kubernetes client, and writes an Info-level audit line for writes, exec,
// STS issuance, and authn/authz/rate-limit denials.
type guard struct {
	auth     func(*http.Request) (*identity.Principal, error)
	defaults RateLimitDefaults
	log      *slog.Logger
	now      func() time.Time

	mu      sync.Mutex
	callers map[string]*callerBudget
	lru     *list.List
}

type callerBudget struct {
	limiter  *rate.Limiter
	qps      float64
	burst    int
	streams  int
	lastSeen time.Time
	elem     *list.Element
}

const maxTrackedCallers = 4096

func newGuard(authFn func(*http.Request) (*identity.Principal, error), defaults RateLimitDefaults, log *slog.Logger) *guard {
	return &guard{
		auth:     authFn,
		defaults: defaults,
		log:      log,
		now:      time.Now,
		callers:  map[string]*callerBudget{},
		lru:      list.New(),
	}
}

// principalFromContext returns the Principal guard already resolved for r.
func principalFromContext(ctx context.Context) (*identity.Principal, bool) {
	p, ok := ctx.Value(principalCtxKey{}).(*identity.Principal)
	return p, ok && p != nil
}

func (g *guard) effective(p *identity.Principal) RateLimitDefaults {
	eff := g.defaults
	if rl := p.RateLimit; rl != nil {
		if rl.QPS > 0 {
			eff.QPS = rl.QPS
		}
		if rl.Burst > 0 {
			eff.Burst = rl.Burst
		}
		if rl.MaxStreams > 0 {
			eff.MaxStreams = rl.MaxStreams
		}
	}
	if eff.QPS > 0 && eff.Burst <= 0 {
		eff.Burst = int(math.Max(1, math.Ceil(eff.QPS*2)))
	}
	return eff
}

func (g *guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		start := g.now()
		sw := &auditWriter{ResponseWriter: w, status: http.StatusOK}
		var p *identity.Principal
		if hasCredential(r) {
			authReq := r
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && r.URL.Path == "/v1/auth/verify" {
				if apiKey := strings.TrimSpace(r.Header.Get("X-Api-Key")); apiKey != "" {
					authReq = r.Clone(r.Context())
					authReq.Header = r.Header.Clone()
					authReq.Header.Set("Authorization", "Bearer "+apiKey)
				}
			}
			if resolved, err := g.auth(authReq); err == nil && resolved != nil {
				p = resolved
				r = r.WithContext(context.WithValue(r.Context(), principalCtxKey{}, p))
			}
		}
		stream := isStreamRequest(r)
		defer func() { g.audit(r, p, sw.status, stream, start) }()

		if p != nil {
			if p.HasRestrictedScopes() && !isScopedKeyAllowedPath(r.URL.Path) {
				writeErr(sw, api.Forbidden(
					"caller "+p.QualifiedUser()+" is restricted to scopes ["+strings.Join(p.Scopes, ",")+"] and cannot access control-plane API",
					"use an unrestricted control-plane key or target a data-plane gateway",
				))
				return
			}
			release, apiErr := g.admit(p, stream)
			if apiErr != nil {
				writeErr(sw, apiErr)
				return
			}
			defer release()
		}
		next.ServeHTTP(sw, r)
	})
}

// admit charges one request against the caller's budget and, for streams,
// reserves a concurrency slot that the returned release frees.
func (g *guard) admit(p *identity.Principal, stream bool) (release func(), apiErr *api.Error) {
	eff := g.effective(p)
	if eff.QPS <= 0 && eff.MaxStreams <= 0 {
		return func() {}, nil
	}
	key := p.QualifiedUser()
	now := g.now()

	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.callers[key]
	if b == nil {
		if !g.evictLocked(now) {
			return nil, &api.Error{
				Status:    http.StatusTooManyRequests,
				Code:      api.CodeClusterBusy,
				Message:   "gateway active caller capacity reached",
				Hint:      "retry shortly after active streams complete",
				Retryable: true,
			}
		}
		b = &callerBudget{}
		if g.lru != nil {
			b.elem = g.lru.PushBack(key)
		}
		g.callers[key] = b
	} else if g.lru != nil && b.elem != nil {
		g.lru.MoveToBack(b.elem)
	}
	b.lastSeen = now
	if eff.QPS > 0 {
		if b.limiter == nil {
			b.limiter = rate.NewLimiter(rate.Limit(eff.QPS), eff.Burst)
		} else if b.qps != eff.QPS || b.burst != eff.Burst {
			// Picks up a hot-reloaded per-key override.
			b.limiter.SetLimitAt(now, rate.Limit(eff.QPS))
			b.limiter.SetBurstAt(now, eff.Burst)
		}
		b.qps, b.burst = eff.QPS, eff.Burst
		if !b.limiter.AllowN(now, 1) {
			return nil, &api.Error{
				Status:    http.StatusTooManyRequests,
				Code:      api.CodeClusterBusy,
				Message:   fmt.Sprintf("caller %s exceeded %g requests/s (burst %d)", key, eff.QPS, eff.Burst),
				Hint:      "back off and retry; ask the platform admin to raise rateLimit for this key",
				Retryable: true,
			}
		}
	} else {
		b.limiter = nil
	}
	if !stream || eff.MaxStreams <= 0 {
		return func() {}, nil
	}
	if b.streams >= eff.MaxStreams {
		return nil, &api.Error{
			Status:    http.StatusTooManyRequests,
			Code:      api.CodeClusterBusy,
			Message:   fmt.Sprintf("caller %s already holds %d concurrent watch/logs/exec streams", key, b.streams),
			Hint:      "close an existing watch, log follow, or exec session first",
			Retryable: true,
		}
	}
	b.streams++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			b.streams--
			b.lastSeen = g.now()
			if g.lru != nil && b.elem != nil {
				g.lru.MoveToBack(b.elem)
			}
			g.mu.Unlock()
		})
	}, nil
}

// evictLocked bounds memory when many distinct JWT subjects appear, using TTL
// expiry followed by LRU eviction of idle entries so len(g.callers) never
// exceeds maxTrackedCallers. Reports whether space is available for a new entry.
func (g *guard) evictLocked(now time.Time) bool {
	if len(g.callers) < maxTrackedCallers {
		return true
	}
	if g.lru != nil {
		for e := g.lru.Front(); e != nil; {
			next := e.Next()
			k, _ := e.Value.(string)
			b := g.callers[k]
			if b == nil {
				g.lru.Remove(e)
				e = next
				continue
			}
			if b.streams == 0 && now.Sub(b.lastSeen) > 10*time.Minute {
				delete(g.callers, k)
				g.lru.Remove(e)
			} else if now.Sub(b.lastSeen) <= 10*time.Minute {
				break
			}
			e = next
		}
		for len(g.callers) >= maxTrackedCallers {
			evicted := false
			for e := g.lru.Front(); e != nil; e = e.Next() {
				k, _ := e.Value.(string)
				b := g.callers[k]
				if b == nil || b.streams == 0 {
					delete(g.callers, k)
					g.lru.Remove(e)
					evicted = true
					break
				}
			}
			if !evicted {
				break
			}
		}
		return len(g.callers) < maxTrackedCallers
	}
	for k, b := range g.callers {
		if b.streams == 0 && now.Sub(b.lastSeen) > 10*time.Minute {
			delete(g.callers, k)
		}
	}
	for k, b := range g.callers {
		if len(g.callers) < maxTrackedCallers {
			break
		}
		if b.streams == 0 {
			delete(g.callers, k)
		}
	}
	return len(g.callers) < maxTrackedCallers
}

func (g *guard) audit(r *http.Request, p *identity.Principal, status int, stream bool, start time.Time) {
	path := r.URL.Path
	isWrite := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	isExec := strings.HasSuffix(path, "exec")
	isSTS := strings.HasPrefix(path, "/v1/sts/") || strings.HasPrefix(path, "/v1/iam:") || strings.HasSuffix(path, "volumes:file-session")
	denied := status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
	if !isWrite && !isExec && !isSTS && !denied {
		return
	}
	caller := "unauthenticated"
	if p != nil {
		caller = p.QualifiedUser()
	}
	if strings.HasPrefix(path, "/v1/auth/verify") && !denied {
		// Edge forward-auth callbacks are high volume and read-only.
		return
	}
	g.log.Info("apiserver: audit",
		"requestId", middleware.GetReqID(r.Context()),
		"caller", caller,
		"method", r.Method,
		"path", path,
		"namespace", namespaceFromPath(r),
		"status", status,
		"stream", stream,
		"duration", g.now().Sub(start).String(),
	)
}

func namespaceFromPath(r *http.Request) string {
	if ns := resolveRequestedNamespace(r); ns != "" {
		return ns
	}
	const marker = "/namespaces/"
	if i := strings.Index(r.URL.Path, marker); i >= 0 {
		rest := r.URL.Path[i+len(marker):]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	return ""
}

func hasCredential(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
		strings.TrimSpace(r.Header.Get("X-Api-Key")) != ""
}

// isScopedKeyAllowedPath lists the only /v1 paths a scope-restricted data-plane
// key (e.g. scopes: ["metrics:read"]) may call on kp-apiserver.
func isScopedKeyAllowedPath(path string) bool {
	switch path {
	case "/v1/auth/verify", "/v1/whoami", "/v1/version", "/v1/.well-known/jwks.json":
		return true
	default:
		return false
	}
}

// isStreamRequest reports long-lived watch, log-follow, and exec requests.
func isStreamRequest(r *http.Request) bool {
	q := r.URL.Query()
	if v := q.Get("watch"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil && b {
			return true
		}
	}
	p := strings.TrimRight(r.URL.Path, "/")
	return strings.HasSuffix(p, "logs") || strings.HasSuffix(p, "exec")
}

// auditWriter records the response status for the audit line while keeping
// streaming (Flush) and http.ResponseController (Unwrap) working.
type auditWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *auditWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *auditWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *auditWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *auditWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
