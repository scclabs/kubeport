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
		"Bearer acme":     {User: "acme", Namespaces: []string{"ext-acme"}, RateLimit: &identity.RateLimit{QPS: 1, Burst: 2, MaxStreams: 1}},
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
		if got := call("Bearer acme", "/v1/namespaces/ext-acme/traintasks"); got != want {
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
	go func() { done <- call("Bearer acme", "/v1/namespaces/ext-acme/traintasks?watch=true") }()
	<-entered
	clock = clock.Add(5 * time.Second)
	if got := call("Bearer acme", "/v1/namespaces/ext-acme/devboxes/b:logs"); got != http.StatusTooManyRequests {
		t.Fatalf("second concurrent stream = %d, want 429", got)
	}
	close(release)
	if got := <-done; got != 200 {
		t.Fatalf("first stream = %d", got)
	}
	clock = clock.Add(5 * time.Second)
	if got := call("Bearer acme", "/v1/namespaces/ext-acme/traintasks?watch=true"); got != 200 {
		t.Fatalf("stream after release = %d, want 200", got)
	}
	if !strings.Contains(logBuf.String(), `"status":429`) || !strings.Contains(logBuf.String(), `"caller":"acme"`) {
		t.Fatalf("429 denials must be audited at Info: %s", logBuf.String())
	}
}

func TestExternalAndPlatformKeysEndToEnd(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveNamespaceGet(w, r, map[string]bool{"team-a": true, "ext-acme": true}) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/workspaces") {
			_, _ = w.Write([]byte(`{"kind":"WorkspaceList","items":[{"metadata":{"name":"team-a"}},{"metadata":{"name":"ext-acme"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
	}))
	defer k8sSrv.Close()

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "root", Namespaces: []string{"*"}}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "acme", Namespaces: []string{"ext-acme"}}, Hash: identity.HashToken(acmeSecret)},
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
	if st, body := getStatus(t, srv, "/v1/namespaces/ext-acme/overview", acmeSecret); st != http.StatusOK {
		t.Fatalf("acme own overview = %d %s", st, body)
	}
	for _, p := range []string{"/v1/overview", "/v1/namespaces/team-a/overview", "/v1/workspaces", "/v1/traintasks"} {
		if st, body := getStatus(t, srv, p, acmeSecret); st != http.StatusForbidden {
			t.Errorf("acme GET %s = %d (%s), want 403", p, st, body)
		}
	}
	if st, body := getStatus(t, srv, "/v1/overview?namespace=ext-acme", acmeSecret); st != http.StatusOK {
		t.Fatalf("acme scoped overview = %d %s", st, body)
	}
}
