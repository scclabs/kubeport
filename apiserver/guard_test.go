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
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

const acmeSecret = "kp_sk_acme"

func TestGuardRateLimitsPerCallerAndCapsStreams(t *testing.T) {
	keys := map[string]*identity.Principal{
		"Bearer acme":     {User: "acme", Namespaces: []string{"acme"}, RateLimit: &identity.RateLimit{QPS: 1, Burst: 2, MaxStreams: 1}},
		"Bearer platform": {User: "platform", Namespaces: []string{"*"}},
	}
	var authCalls atomic.Int32
	var logBuf bytes.Buffer
	g := newGuard(func(r *http.Request) (*identity.Principal, error) {
		authCalls.Add(1)
		return keys[r.Header.Get("Authorization")], nil
	}, RateLimitDefaults{}, slog.New(slog.NewJSONHandler(&logBuf, nil)))
	clock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return clock }

	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := principalFromContext(r.Context()); !ok {
			t.Error("principal not stashed in context")
		}
		if r.URL.Query().Get("watch") == "true" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))
	call := func(auth, path string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	for i, want := range []int{200, 200, 429} {
		if got := call("Bearer acme", "/v1/namespaces/acme/traintasks"); got != want {
			t.Fatalf("acme request %d = %d, want %d", i, got, want)
		}
	}
	// Other callers have independent (here: unlimited) budgets.
	for range 5 {
		if got := call("Bearer platform", "/v1/traintasks"); got != 200 {
			t.Fatalf("platform request = %d", got)
		}
	}
	// Refill after one second.
	clock = clock.Add(time.Second)
	done := make(chan int)
	go func() { done <- call("Bearer acme", "/v1/namespaces/acme/traintasks?watch=true") }()
	<-entered
	clock = clock.Add(5 * time.Second)
	// A DevBox literally named "logs" is a unary GET, NOT a stream (S-29).
	if got := call("Bearer acme", "/v1/namespaces/acme/devboxes/logs"); got != http.StatusOK {
		t.Fatalf("unary GET on resource named 'logs' = %d, want 200", got)
	}
	clock = clock.Add(5 * time.Second)
	if got := call("Bearer acme", "/v1/namespaces/acme/devboxes/b:logs"); got != http.StatusTooManyRequests {
		t.Fatalf("second concurrent stream = %d, want 429", got)
	}
	close(release)
	if got := <-done; got != 200 {
		t.Fatalf("first stream = %d", got)
	}
	clock = clock.Add(5 * time.Second)
	if got := call("Bearer acme", "/v1/namespaces/acme/traintasks?watch=true"); got != 200 {
		t.Fatalf("stream after release = %d, want 200", got)
	}
	if !strings.Contains(logBuf.String(), `"status":429`) || !strings.Contains(logBuf.String(), `"caller":"acme"`) {
		t.Fatalf("429 denials must be audited at Info: %s", logBuf.String())
	}
}

func TestExternalAndPlatformKeysEndToEnd(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveNamespaceGet(w, r, map[string]bool{"team-a": true, "acme": true}) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/workspaces") {
			_, _ = w.Write([]byte(`{"kind":"WorkspaceList","items":[{"metadata":{"name":"team-a"}},{"metadata":{"name":"acme"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "root", Namespaces: []string{"*"}}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "acme", Namespaces: []string{"acme"}}, Hash: identity.HashToken(acmeSecret)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	var list struct {
		Items []map[string]any `json:"items"`
	}
	getJSON(t, srv, "/v1/workspaces", testSecret, &list)
	if len(list.Items) != 2 {
		t.Fatalf("root workspace list = %+v, want both", list.Items)
	}

	// External tenant: own namespace only, no cluster-wide overview.
	if st, body := getStatus(t, srv, "/v1/namespaces/acme/overview", acmeSecret); st != http.StatusOK {
		t.Fatalf("acme own overview = %d %s", st, body)
	}
	for _, p := range []string{"/v1/overview", "/v1/namespaces/team-a/overview", "/v1/workspaces", "/v1/traintasks"} {
		if st, body := getStatus(t, srv, p, acmeSecret); st != http.StatusForbidden {
			t.Errorf("acme GET %s = %d (%s), want 403", p, st, body)
		}
	}
	if st, body := getStatus(t, srv, "/v1/overview?namespace=acme", acmeSecret); st != http.StatusOK {
		t.Fatalf("acme scoped overview = %d %s", st, body)
	}
}

func TestGuardRateLimitsCallerAndCapsCallerMap(t *testing.T) {
	k8sSrv := newFakeLocalAPIServer(t)
	keysPath := writeTestKeysFile(t, []identity.Key{
		{
			Principal: identity.Principal{
				User:       "acme",
				KeyID:      "edge",
				Namespaces: []string{"team-a"},
				RateLimit:  &identity.RateLimit{QPS: 1, Burst: 2},
			},
			Hash: identity.HashToken(westSecret),
		},
	})
	var logBuf bytes.Buffer
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	s.guard.log = slog.New(slog.NewJSONHandler(&logBuf, nil))
	srv := newTestHTTPServer(t, s)

	// Per-caller rate limiting must apply and audit denied calls with the resolved
	// principal (never "unauthenticated").
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/whoami", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+westSecret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("Bearer call %d = %d, want %d", i, resp.StatusCode, want)
		}
	}
	if !strings.Contains(logBuf.String(), `"caller":"acme@edge"`) || strings.Contains(logBuf.String(), `"caller":"unauthenticated"`) {
		t.Fatalf("rate-limited audit log must record acme@edge, got: %s", logBuf.String())
	}

	// X-Api-Key must NOT authenticate gateway routes.
	reqOv, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/namespaces/team-a/overview", http.NoBody)
	reqOv.Header.Set("X-Api-Key", westSecret)
	respOv, err := http.DefaultClient.Do(reqOv)
	if err != nil {
		t.Fatal(err)
	}
	_ = respOv.Body.Close()
	if respOv.StatusCode != http.StatusUnauthorized {
		t.Fatalf("X-Api-Key on /overview = %d, want 401", respOv.StatusCode)
	}

	// Distinct-subject burst within 10 minutes must never grow callers beyond maxTrackedCallers.
	clock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := newGuard(func(r *http.Request) (*identity.Principal, error) {
		sub := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return &identity.Principal{User: sub, Namespaces: []string{"team-a"}}, nil
	}, RateLimitDefaults{QPS: 10, Burst: 20}, slog.New(slog.NewJSONHandler(&logBuf, nil)))
	g.now = func() time.Time { return clock }
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := range maxTrackedCallers + 500 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer subj-%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("burst request %d = %d, want 200", i, rec.Code)
		}
	}
	gotTracked := g.trackedCallerCount()
	if gotTracked > maxTrackedCallers {
		t.Fatalf("tracked callers = %d, exceeds cap %d", gotTracked, maxTrackedCallers)
	}
}

func TestGuardStreamReleaseMovesLRUToBack(t *testing.T) {
	clock := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	g := newGuard(func(r *http.Request) (*identity.Principal, error) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return &identity.Principal{User: user, Namespaces: []string{"team-a"}}, nil
	}, RateLimitDefaults{QPS: 100, Burst: 100, MaxStreams: 2}, slog.New(slog.NewJSONHandler(&logBuf, nil)))
	g.now = func() time.Time { return clock }

	// Pick two subjects mapping to the exact same guard shard to test per-shard LRU ordering.
	callerA := "caller-a"
	keyA := (&identity.Principal{User: callerA}).SubjectKey()
	targetShard := shardIndex(keyA)
	var callerB, keyB string
	for i := range 1000 {
		cand := fmt.Sprintf("caller-b-%d", i)
		ck := (&identity.Principal{User: cand}).SubjectKey()
		if shardIndex(ck) == targetShard {
			callerB, keyB = cand, ck
			break
		}
	}

	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") == "true" {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))

	doneA := make(chan int, 1)
	go func() {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-a/devboxes?watch=true", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+callerA)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		doneA <- rec.Code
	}()
	<-entered

	clock = clock.Add(time.Minute)
	reqB := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
	reqB.Header.Set("Authorization", "Bearer "+callerB)
	h.ServeHTTP(httptest.NewRecorder(), reqB)

	clock = clock.Add(4 * time.Minute)
	close(release)
	if code := <-doneA; code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", code)
	}

	sh := &g.shards[targetShard]
	sh.mu.Lock()
	frontKey, _ := sh.lru.Front().Value.(string)
	backKey, _ := sh.lru.Back().Value.(string)
	sh.mu.Unlock()
	if frontKey != keyB || backKey != keyA {
		t.Fatalf("LRU order after stream release: front=%q back=%q, want front=%q back=%q", frontKey, backKey, keyB, keyA)
	}
}
