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
	"hash/fnv"
	"log/slog"
	"math"
	"net"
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

// RateLimitDefaults is the gateway-wide per-caller and pre-auth IP budget.
// Keys may override caller fields with identity.Principal.RateLimit.
// Zero disables caller limits; zero IPQPS uses preAuthPerIPQPS (negative disables).
type RateLimitDefaults struct {
	QPS        float64
	Burst      int
	MaxStreams int
	IPQPS      float64
	IPBurst    int
}

type principalCtxKey struct{}

const (
	maxTrackedCallers  = 4096
	guardShardCount    = 64
	perShardCallerCap  = maxTrackedCallers / guardShardCount // 64 callers per shard (4096 total)
	preAuthPerIPQPS    = 100.0
	preAuthPerIPBurst  = 200
	perShardIPCap      = 64
	callerIdleEvictTTL = 10 * time.Minute
)

type guardShard struct {
	mu      sync.Mutex
	callers map[string]*callerBudget
	lru     *list.List
}

type ipBudget struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

type ipGuardShard struct {
	mu  sync.Mutex
	ips map[string]*ipBudget
}

// guard is the /v1 caller middleware: it enforces pre-auth IP flood protection,
// authenticates once per request (stashing the Principal in context), enforces
// 64-shard lock-reduced per-caller token-bucket and concurrent-stream limits,
// and emits structured Info-level audit records.
type guard struct {
	auth     func(*http.Request) (*identity.Principal, error)
	defaults RateLimitDefaults
	log      *slog.Logger
	metrics  *gatewayMetrics
	now      func() time.Time

	shards   [guardShardCount]guardShard
	ipShards [guardShardCount]ipGuardShard
}

type callerBudget struct {
	limiter  *rate.Limiter
	qps      float64
	burst    int
	streams  int
	lastSeen time.Time
	elem     *list.Element
}

func newGuard(authFn func(*http.Request) (*identity.Principal, error), defaults RateLimitDefaults, log *slog.Logger) *guard {
	return newGuardWithMetrics(authFn, defaults, log, nil)
}

func newGuardWithMetrics(authFn func(*http.Request) (*identity.Principal, error), defaults RateLimitDefaults, log *slog.Logger, m *gatewayMetrics) *guard {
	if log == nil {
		log = slog.Default()
	}
	g := &guard{
		auth:     authFn,
		defaults: defaults,
		log:      log,
		metrics:  m,
		now:      time.Now,
	}
	for i := range guardShardCount {
		g.shards[i].callers = make(map[string]*callerBudget)
		g.shards[i].lru = list.New()
		g.ipShards[i].ips = make(map[string]*ipBudget)
	}
	return g
}

func shardIndex(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return h.Sum32() & (guardShardCount - 1)
}

func (g *guard) trackedCallerCount() int {
	total := 0
	for i := range guardShardCount {
		sh := &g.shards[i]
		sh.mu.Lock()
		total += len(sh.callers)
		sh.mu.Unlock()
	}
	return total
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
		stream := isStreamRequest(r)

		var p *identity.Principal
		defer func() { g.audit(r, p, sw.status, stream, start) }()

		if hasCredential(r) {
			if g.isIPCoolingDown(r) {
				if g.metrics != nil {
					g.metrics.rateRejectedPreAuth.Add(1)
				}
				sw.Header().Set("Retry-After", "1")
				writeErr(sw, api.TooManyRequests("too many unauthenticated or invalid credential requests from client IP", "check your Bearer credential and retry shortly"))
				return
			}
			resolved, err := g.auth(r)
			if err == nil && resolved != nil {
				p = resolved
				r = r.WithContext(context.WithValue(r.Context(), principalCtxKey{}, p))
			} else {
				if g.metrics != nil {
					g.metrics.authFailures.Add(1)
				}
				if !g.allowUnauthIP(r) {
					if g.metrics != nil {
						g.metrics.rateRejectedPreAuth.Add(1)
					}
					sw.Header().Set("Retry-After", "1")
					writeErr(sw, api.TooManyRequests("too many unauthenticated or invalid credential requests from client IP", "check your Bearer credential and retry shortly"))
					return
				}
			}
		}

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

func (g *guard) effectiveIPRate() (qps float64, burst int, enabled bool) {
	if g.defaults.IPQPS < 0 {
		return 0, 0, false
	}
	qps = g.defaults.IPQPS
	if qps == 0 {
		qps = preAuthPerIPQPS
	}
	burst = g.defaults.IPBurst
	if burst <= 0 {
		if g.defaults.IPQPS == 0 {
			burst = preAuthPerIPBurst
		} else {
			burst = int(math.Max(1, math.Ceil(qps*2)))
		}
	}
	return qps, burst, true
}

func (g *guard) isIPCoolingDown(r *http.Request) bool {
	_, _, enabled := g.effectiveIPRate()
	if !enabled {
		return false
	}
	ip := clientRemoteIP(r.RemoteAddr)
	if ip == "" {
		return false
	}
	now := g.now()
	sh := &g.ipShards[shardIndex(ip)]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	b := sh.ips[ip]
	if b == nil {
		return false
	}
	return b.limiter.TokensAt(now) < 1.0
}

func (g *guard) allowUnauthIP(r *http.Request) bool {
	qps, burst, enabled := g.effectiveIPRate()
	if !enabled {
		return true
	}
	ip := clientRemoteIP(r.RemoteAddr)
	if ip == "" {
		return true
	}
	now := g.now()
	sh := &g.ipShards[shardIndex(ip)]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	b := sh.ips[ip]
	if b == nil {
		if len(sh.ips) >= perShardIPCap {
			for k, entry := range sh.ips {
				if now.Sub(entry.lastSeen) > time.Minute {
					delete(sh.ips, k)
				}
			}
			for k := range sh.ips {
				if len(sh.ips) < perShardIPCap {
					break
				}
				delete(sh.ips, k)
			}
		}
		b = &ipBudget{limiter: rate.NewLimiter(rate.Limit(qps), burst)}
		sh.ips[ip] = b
	}
	b.lastSeen = now
	return b.limiter.AllowN(now, 1)
}

func clientRemoteIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

// admit charges one request against the caller's sharded budget and, for
// streams, reserves a concurrency slot that the returned release frees.
func (g *guard) admit(p *identity.Principal, stream bool) (release func(), apiErr *api.Error) {
	eff := g.effective(p)
	if eff.QPS <= 0 && eff.MaxStreams <= 0 {
		if stream && g.metrics != nil {
			g.metrics.activeStreams.Add(1)
			var once sync.Once
			return func() { once.Do(func() { g.metrics.activeStreams.Add(-1) }) }, nil
		}
		return func() {}, nil
	}

	// Collision-free internal budget key (distinguishes static/SA/JWT sources, S-21).
	budgetKey := p.SubjectKey()
	displayCaller := p.QualifiedUser()
	now := g.now()

	sh := &g.shards[shardIndex(budgetKey)]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	b := sh.callers[budgetKey]
	if b == nil {
		// cluster-admin principals are exempt from active-stream map saturation (S-12).
		if !sh.evictLocked(now) && !p.IsClusterAdmin() {
			if g.metrics != nil {
				g.metrics.rateRejectedStreams.Add(1)
			}
			return nil, &api.Error{
				Status:    http.StatusTooManyRequests,
				Code:      api.CodeClusterBusy,
				Message:   "gateway active caller capacity reached",
				Hint:      "retry shortly after active streams complete",
				Retryable: true,
			}
		}
		b = &callerBudget{}
		b.elem = sh.lru.PushBack(budgetKey)
		sh.callers[budgetKey] = b
	} else if b.elem != nil {
		sh.lru.MoveToBack(b.elem)
	}
	b.lastSeen = now

	if eff.QPS > 0 {
		if b.limiter == nil {
			b.limiter = rate.NewLimiter(rate.Limit(eff.QPS), eff.Burst)
		} else if b.qps != eff.QPS || b.burst != eff.Burst {
			b.limiter.SetLimitAt(now, rate.Limit(eff.QPS))
			b.limiter.SetBurstAt(now, eff.Burst)
		}
		b.qps, b.burst = eff.QPS, eff.Burst
		if !b.limiter.AllowN(now, 1) {
			if g.metrics != nil {
				g.metrics.rateRejectedQPS.Add(1)
			}
			return nil, &api.Error{
				Status:    http.StatusTooManyRequests,
				Code:      api.CodeClusterBusy,
				Message:   fmt.Sprintf("caller %s exceeded %g requests/s (burst %d)", displayCaller, eff.QPS, eff.Burst),
				Hint:      "back off and retry; ask the platform admin to raise rateLimit for this key",
				Retryable: true,
			}
		}
	} else {
		b.limiter = nil
	}

	if !stream {
		return func() {}, nil
	}
	if eff.MaxStreams > 0 && b.streams >= eff.MaxStreams {
		if g.metrics != nil {
			g.metrics.rateRejectedStreams.Add(1)
		}
		return nil, &api.Error{
			Status:    http.StatusTooManyRequests,
			Code:      api.CodeClusterBusy,
			Message:   fmt.Sprintf("caller %s already holds %d concurrent watch/logs/exec streams", displayCaller, b.streams),
			Hint:      "close an existing watch, log follow, or exec session first",
			Retryable: true,
		}
	}
	b.streams++
	if g.metrics != nil {
		g.metrics.activeStreams.Add(1)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if g.metrics != nil {
				g.metrics.activeStreams.Add(-1)
			}
			sh.mu.Lock()
			b.streams--
			b.lastSeen = g.now()
			if b.elem != nil {
				sh.lru.MoveToBack(b.elem)
			}
			sh.mu.Unlock()
		})
	}, nil
}

func (sh *guardShard) evictLocked(now time.Time) bool {
	if len(sh.callers) < perShardCallerCap {
		return true
	}
	for e := sh.lru.Front(); e != nil; {
		next := e.Next()
		k, _ := e.Value.(string)
		b := sh.callers[k]
		if b == nil {
			sh.lru.Remove(e)
			e = next
			continue
		}
		if b.streams == 0 && now.Sub(b.lastSeen) > callerIdleEvictTTL {
			delete(sh.callers, k)
			sh.lru.Remove(e)
		} else if now.Sub(b.lastSeen) <= callerIdleEvictTTL {
			break
		}
		e = next
	}
	for len(sh.callers) >= perShardCallerCap {
		evicted := false
		for e := sh.lru.Front(); e != nil; e = e.Next() {
			k, _ := e.Value.(string)
			b := sh.callers[k]
			if b == nil || b.streams == 0 {
				delete(sh.callers, k)
				sh.lru.Remove(e)
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
	return len(sh.callers) < perShardCallerCap
}

func (g *guard) audit(r *http.Request, p *identity.Principal, status int, stream bool, start time.Time) {
	path := r.URL.Path
	isWrite := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	isExec := isTroubleshootingActionPath(path, "exec")
	isSTS := strings.HasPrefix(path, "/v1/sts/") || strings.HasSuffix(path, "/volumes:file-session")
	denied := status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
	if !isWrite && !isExec && !isSTS && !denied {
		return
	}
	caller := "unauthenticated"
	if p != nil {
		caller = p.QualifiedUser()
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
	return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func isScopedKeyAllowedPath(path string) bool {
	switch path {
	case "/v1/whoami", "/v1/version", "/v1/.well-known/jwks.json":
		return true
	default:
		return false
	}
}

// isStreamRequest classifies long-lived watch, log, and exec streams while
// avoiding false positives on resources literally named "logs" or "exec" (S-29).
func isStreamRequest(r *http.Request) bool {
	if r.Method == http.MethodGet {
		if v := r.URL.Query().Get("watch"); v != "" {
			if b, err := strconv.ParseBool(v); err == nil && b {
				return true
			}
		}
	}
	p := strings.TrimRight(r.URL.Path, "/")
	return isTroubleshootingActionPath(p, "logs") || isTroubleshootingActionPath(p, "exec")
}

// isTroubleshootingActionPath matches "/v1/namespaces/{ns}/{resource}/{name}:{action}"
// and "/v1/namespaces/{ns}/{resource}/{name}/{action}", but NEVER a resource item
// path "/v1/namespaces/{ns}/{resource}/{action}" where the resource itself is named "logs".
func isTroubleshootingActionPath(p, action string) bool {
	p = strings.TrimRight(p, "/")
	if strings.HasSuffix(p, ":"+action) {
		return true
	}
	// Slash-style action requires 6 segments: ["v1","namespaces",ns,resource,name,action].
	if !strings.HasSuffix(p, "/"+action) {
		return false
	}
	segs := strings.Split(strings.Trim(p, "/"), "/")
	return len(segs) == 6 && segs[0] == "v1" && segs[1] == "namespaces" && segs[4] != "" && segs[5] == action
}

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
