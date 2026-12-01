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

// Package deprecation marks the gateway's domain write endpoints that internal
// platforms are moving to native CRDs (plan D2=B, D4=A) and measures their
// remaining traffic.
//
// The gateway sunset rule is "zero write traffic for two continuous weeks", so
// the package has to make zero visible as well as non-zero: every matching
// write gets a Deprecation header, a structured `deprecated_write` log event
// (the durable record the two-week audit reads) and an in-process counter
// exposed at /metrics and /v1/deprecations.
package deprecation

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Permanent actions are gateway capabilities that stay after the CRUD write
// paths are retired: they stream, diagnose or hand out data-plane sessions and
// have no native CRD equivalent.
var PermanentActions = []string{"exec", "logs", "diagnose", "file-session", "endpoints"}

// Family is one resource family whose write path is being retired.
type Family struct {
	// Name is the URL collection segment, e.g. "devboxes".
	Name string
	// Replacement names the native API callers should write instead.
	Replacement string
	// Scope records where the collection lives: "namespace", "cluster" or "both".
	Scope string
}

// DefaultFamilies is every collection whose write path moves to a native CRD.
// Read-only families (instancetypes, storageclasses, usage) are absent on
// purpose: they keep serving traffic after Phase 3.
//
// workspaces and volumes are absent too (decision D5): their writes carry
// guardrails with no native home while D2=B freezes the admission webhooks —
// Namespace/ResourceQuota provisioning for Workspace, and the mounted-volume,
// RWO, system-volume, FileServer and recycle-bin rules for PVCs. The k8s proxy
// keeps both read-only for the same reason, so they are permanent Domain API
// write paths, not deprecated ones.
func DefaultFamilies() []Family {
	return []Family{
		{Name: "devboxes", Replacement: "DevBox (devbox.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "imagebuilds", Replacement: "ImageBuild (imgbuild.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "models", Replacement: "ModelArtifact/ModelCache (modelhub.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "traintasks", Replacement: "TrainTask (trainjob.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "traintaskgroups", Replacement: "TrainTaskGroup (trainjob.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "benchmarks", Replacement: "BenchmarkSuite (trainjob.scclabs.dev/v1alpha1)", Scope: "namespace"},
		{Name: "inferenceservices", Replacement: "InferenceService (infer.scclabs.dev/v1alpha1)", Scope: "namespace"},
	}
}

// ParseSunsetDate accepts a calendar date (2027-01-15) or a full RFC3339
// timestamp. A bare date resolves to the end of that day in UTC, which is the
// conventional reading of a Sunset date.
func ParseSunsetDate(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("want YYYY-MM-DD or RFC3339: %w", err)
	}
	return t.Add(24*time.Hour - time.Second).UTC(), nil
}

// Options configures a Registry.
type Options struct {
	Families []Family
	// Sunset is advertised in the Sunset header when non-zero. Leave zero until
	// the D4 audit window closes; the header is a promise to clients.
	Sunset time.Time
	Logger *slog.Logger
	// Now is overridable for tests.
	Now func() time.Time
}

// Stat is the traffic observed for one family since startup.
type Stat struct {
	Writes    map[string]uint64
	FirstSeen time.Time
	LastSeen  time.Time
}

// Total sums the per-method counts.
func (s Stat) Total() uint64 {
	var n uint64
	for _, v := range s.Writes {
		n += v
	}
	return n
}

// Registry classifies deprecated writes, annotates them and keeps their counts.
type Registry struct {
	families []Family
	index    map[string]Family
	sunset   time.Time
	log      *slog.Logger
	now      func() time.Time
	started  time.Time

	mu    sync.Mutex
	stats map[string]*Stat
}

// New builds a Registry. A nil logger falls back to slog.Default.
func New(opts Options) *Registry {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	families := opts.Families
	if families == nil {
		families = DefaultFamilies()
	}
	index := make(map[string]Family, len(families))
	for _, f := range families {
		index[f.Name] = f
	}
	started := now()
	stats := make(map[string]*Stat, len(families))
	for _, f := range families {
		stats[f.Name] = &Stat{Writes: map[string]uint64{}}
	}
	return &Registry{
		families: families, index: index, sunset: opts.Sunset,
		log: log, now: now, started: started, stats: stats,
	}
}

// Families returns the configured families in declaration order.
func (r *Registry) Families() []Family { return slices.Clone(r.families) }

// Middleware annotates and counts deprecated domain writes. Every other
// request passes through untouched.
func (r *Registry) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		family, ok := r.Classify(req.Method, req.URL.Path)
		if !ok {
			next.ServeHTTP(w, req)
			return
		}
		h := w.Header()
		h.Set("Deprecation", "true")
		if !r.sunset.IsZero() {
			h.Set("Sunset", r.sunset.UTC().Format(http.TimeFormat))
		}
		// RFC 7234 warning so clients that surface warnings show the reason.
		h.Set("Warning", fmt.Sprintf(`299 - "kubeport: this write path is deprecated; use %s"`, family.Replacement))
		r.record(family, req)
		next.ServeHTTP(w, req)
	})
}

// Classify reports whether the request is a deprecated domain write and which
// family it belongs to.
func (r *Registry) Classify(method, path string) (Family, bool) {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return Family{}, false
	}
	name, action := familyOf(path)
	if name == "" {
		return Family{}, false
	}
	if slices.Contains(PermanentActions, action) {
		return Family{}, false
	}
	family, ok := r.index[name]
	return family, ok
}

// familyOf extracts the collection and trailing action from a domain path.
//
//	/v1/namespaces/{ns}/devboxes            -> devboxes, ""
//	/v1/namespaces/{ns}/devboxes/x:exec     -> devboxes, exec
//	/v1/namespaces/{ns}/volumes:file-session -> volumes, file-session
//	/v1/workspaces/{name}                   -> workspaces, ""
//	/v1/workspaces/{ws}/devboxes            -> devboxes, ""
func familyOf(path string) (family, action string) {
	segs := splitPath(path)
	if len(segs) < 2 || segs[0] != "v1" {
		return "", ""
	}
	rest := segs[1:]
	switch rest[0] {
	case "namespaces":
		if len(rest) < 3 {
			return "", ""
		}
		return familyAndAction(rest[2:])
	case "workspaces":
		if len(rest) <= 2 {
			return "workspaces", ""
		}
		return familyAndAction(rest[2:])
	default:
		return "", ""
	}
}

// familyAndAction reads the collection and any trailing action from the
// segments after the scope. The action may ride on the collection segment
// (volumes:file-session) or on a member segment (devboxes/box-1:exec).
func familyAndAction(segs []string) (family, action string) {
	family, action = splitAction(segs[0])
	if action != "" {
		return family, action
	}
	for _, seg := range segs[1:] {
		if _, act := splitAction(seg); act != "" {
			return family, act
		}
	}
	return family, ""
}

// splitAction separates a "collection:action" segment.
func splitAction(seg string) (family, action string) {
	if i := strings.IndexByte(seg, ':'); i >= 0 {
		return seg[:i], seg[i+1:]
	}
	return seg, ""
}

func splitPath(p string) []string {
	out := make([]string, 0, 5)
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			if i > start {
				out = append(out, p[start:i])
			}
			start = i + 1
		}
	}
	return out
}

func (r *Registry) record(family Family, req *http.Request) {
	now := r.now()
	r.mu.Lock()
	stat := r.stats[family.Name]
	if stat == nil {
		stat = &Stat{Writes: map[string]uint64{}}
		r.stats[family.Name] = stat
	}
	stat.Writes[req.Method]++
	if stat.FirstSeen.IsZero() {
		stat.FirstSeen = now
	}
	stat.LastSeen = now
	total := stat.Total()
	r.mu.Unlock()

	// The durable record: the two-week zero-traffic audit reads this event from
	// the log pipeline, because in-process counters reset on restart.
	r.log.Info("apiserver: deprecated write path",
		"event", "deprecated_write", "family", family.Name, "method", req.Method,
		"path", req.URL.Path, "replacement", family.Replacement, "family_total", total)
}

// Snapshot returns a copy of the current counters.
func (r *Registry) Snapshot() map[string]Stat {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]Stat, len(r.stats))
	for name, stat := range r.stats {
		writes := make(map[string]uint64, len(stat.Writes))
		for method, n := range stat.Writes {
			writes[method] = n
		}
		out[name] = Stat{Writes: writes, FirstSeen: stat.FirstSeen, LastSeen: stat.LastSeen}
	}
	return out
}

// StartedAt reports when this process began counting.
func (r *Registry) StartedAt() time.Time { return r.started }

// ServeMetrics writes the Prometheus text exposition. Every family is exported
// from the first scrape even at zero, so a dashboard shows absence of traffic
// rather than absence of a series.
func (r *Registry) ServeMetrics(w http.ResponseWriter, _ *http.Request) {
	snapshot := r.Snapshot()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	// The exposition is assembled first so every write to the response is a
	// single checked call.
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	p("# HELP kubeport_deprecated_write_requests_total Deprecated domain write requests since process start.\n")
	p("# TYPE kubeport_deprecated_write_requests_total counter\n")
	for _, family := range r.families {
		stat := snapshot[family.Name]
		methods := sortedKeys(stat.Writes)
		if len(methods) == 0 {
			p("kubeport_deprecated_write_requests_total{family=%q,method=\"none\"} 0\n", family.Name)
			continue
		}
		for _, method := range methods {
			p("kubeport_deprecated_write_requests_total{family=%q,method=%q} %d\n",
				family.Name, method, stat.Writes[method])
		}
	}
	p("# HELP kubeport_deprecated_write_last_seen_timestamp_seconds Unix time of the last deprecated write per family.\n")
	p("# TYPE kubeport_deprecated_write_last_seen_timestamp_seconds gauge\n")
	for _, family := range r.families {
		stat := snapshot[family.Name]
		seen := 0.0
		if !stat.LastSeen.IsZero() {
			seen = float64(stat.LastSeen.Unix())
		}
		p("kubeport_deprecated_write_last_seen_timestamp_seconds{family=%q} %s\n",
			family.Name, strconv.FormatFloat(seen, 'f', 0, 64))
	}
	p("# HELP kubeport_deprecation_window_start_timestamp_seconds Unix time this process began counting deprecated writes.\n")
	p("# TYPE kubeport_deprecation_window_start_timestamp_seconds gauge\n")
	p("kubeport_deprecation_window_start_timestamp_seconds %d\n", r.started.Unix())

	_, _ = io.WriteString(w, b.String())
}

// FamilyReport is one family's row in the /v1/deprecations document.
type FamilyReport struct {
	Family      string            `json:"family"`
	Replacement string            `json:"replacement"`
	Collection  string            `json:"collection"`
	Writes      map[string]uint64 `json:"writes"`
	Total       uint64            `json:"total"`
	FirstSeen   *time.Time        `json:"firstSeen,omitempty"`
	LastSeen    *time.Time        `json:"lastSeen,omitempty"`
	ZeroThisRun bool              `json:"zeroThisRun"`
}

// Report is the /v1/deprecations body.
type Report struct {
	WindowStartedAt time.Time      `json:"windowStartedAt"`
	Sunset          *time.Time     `json:"sunset,omitempty"`
	Note            string         `json:"note"`
	Families        []FamilyReport `json:"families"`
}

// BuildReport renders the current state as the API document.
func (r *Registry) BuildReport() Report {
	snapshot := r.Snapshot()
	rep := Report{
		WindowStartedAt: r.started,
		Note: "Counters cover this process only. The durable zero-traffic audit for the " +
			"two-week sunset window reads the apiserver \"deprecated_write\" log events.",
		Families: make([]FamilyReport, 0, len(r.families)),
	}
	if !r.sunset.IsZero() {
		sunset := r.sunset.UTC()
		rep.Sunset = &sunset
	}
	for _, family := range r.families {
		stat := snapshot[family.Name]
		row := FamilyReport{
			Family:      family.Name,
			Replacement: family.Replacement,
			Collection:  collectionOf(family),
			Writes:      stat.Writes,
			Total:       stat.Total(),
			ZeroThisRun: stat.Total() == 0,
		}
		if row.Writes == nil {
			row.Writes = map[string]uint64{}
		}
		if !stat.FirstSeen.IsZero() {
			first := stat.FirstSeen
			row.FirstSeen = &first
			last := stat.LastSeen
			row.LastSeen = &last
		}
		rep.Families = append(rep.Families, row)
	}
	return rep
}

// ServeReport writes the /v1/deprecations JSON document.
func (r *Registry) ServeReport(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(r.BuildReport())
}

// collectionOf renders the family's canonical (non-alias) route.
func collectionOf(family Family) string {
	if family.Scope == "cluster" {
		return "/v1/" + family.Name
	}
	return "/v1/namespaces/{namespace}/" + family.Name
}

func sortedKeys(m map[string]uint64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
