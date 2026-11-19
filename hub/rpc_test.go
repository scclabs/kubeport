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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	kubeportv1 "github.com/scclabs/kubeport/hub/api/gen/kubeport/v1"
	"github.com/scclabs/kubeport/hub/api/gen/kubeport/v1/kubeportv1connect"
	"github.com/scclabs/kubeport/hub/server"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const testSecret = "secret-alice"

// newRPCHub builds a hub with one real API key and no management client.
//
// The queries these tests exercise (identity, the kind catalog) never touch a
// cluster, so a nil client is honest: if an RPC method reached for the
// management cluster before authenticating, the test would panic rather than
// pass.
func newRPCHub(t *testing.T) *Hub {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := fmt.Sprintf("keys:\n  - user: alice\n    keyID: acme\n    hash: %s\n", identity.HashToken(testSecret))
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{KeysFile: path, DefaultTimeout: time.Second}, nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

// newRPCserver mounts the hub's real route table and returns its base URL.
// Using the gateway's Handler rather than rpcHandler() alone is deliberate:
// the endpoint's authentication must survive being reached at the path it is
// actually served on, not only in isolation.
func newRPCserver(t *testing.T, h *Hub) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(server.New(h.Routes(), h.log).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func authenticated[T any](req *connect.Request[T]) *connect.Request[T] {
	req.Header().Set("Authorization", "Bearer "+testSecret)
	return req
}

// TestRPCRejectsUnauthenticated is the security boundary: the Connect surface
// is a second door to the same fleet, so an anonymous call must be refused
// before any handler runs.
func TestRPCRejectsUnauthenticated(t *testing.T) {
	h := newRPCHub(t)
	srv := newRPCserver(t, h)

	client := kubeportv1connect.NewClusterServiceClient(srv.Client(), srv.URL+rpcPrefix)
	_, err := client.List(context.Background(), connect.NewRequest(&kubeportv1.ListClustersRequest{}))
	if err == nil {
		t.Fatal("an unauthenticated List was served")
	}
	if got := connect.CodeOf(err); got != connect.CodeUnauthenticated {
		t.Fatalf("code = %v, want unauthenticated (%v)", got, err)
	}
}

// TestRPCMethodsFailClosedWithoutPrincipal proves the per-method check is real
// even if a future refactor lets a request past the middleware.
func TestRPCMethodsFailClosedWithoutPrincipal(t *testing.T) {
	h := newRPCHub(t)
	_, err := (&clusterRPC{h: h}).List(context.Background(), connect.NewRequest(&kubeportv1.ListClustersRequest{}))
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("code = %v, want unauthenticated (%v)", connect.CodeOf(err), err)
	}
}

// TestKindsRPCMatchesREST pins the two protocols together: the same catalog
// must come back over RPC and over GET /api/v1/kinds, because an agent that
// introspects over one and writes manifests for the other must not be told two
// different things.
func TestKindsRPCMatchesREST(t *testing.T) {
	h := newRPCHub(t)
	srv := newRPCserver(t, h)

	rpcClient := kubeportv1connect.NewKindServiceClient(srv.Client(), srv.URL+rpcPrefix)
	resp, err := rpcClient.List(context.Background(), authenticated(connect.NewRequest(&kubeportv1.ListKindsRequest{})))
	if err != nil {
		t.Fatalf("KindService.List: %v", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/v1/kinds", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testSecret)
	httpResp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/kinds: %v", err)
	}
	defer httpResp.Body.Close()
	var rest struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&rest); err != nil {
		t.Fatalf("decode /api/v1/kinds: %v", err)
	}

	if rest.Total != len(kinds.Kinds) {
		t.Fatalf("REST total = %d, want %d", rest.Total, len(kinds.Kinds))
	}
	if int(resp.Msg.GetTotal()) != rest.Total {
		t.Fatalf("RPC total = %d, REST total = %d", resp.Msg.GetTotal(), rest.Total)
	}
	if len(resp.Msg.GetItems()) != len(rest.Items) {
		t.Fatalf("RPC items = %d, REST items = %d", len(resp.Msg.GetItems()), len(rest.Items))
	}
	for i := range rest.Items {
		if got := resp.Msg.GetItems()[i].GetName(); got != rest.Items[i].Name {
			t.Fatalf("item %d: RPC name = %q, REST name = %q", i, got, rest.Items[i].Name)
		}
	}
}
