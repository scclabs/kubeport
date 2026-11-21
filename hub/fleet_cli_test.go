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
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/scclabs/kubeport/cli"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/identity"
)

// TestKPCTLReadsEachClusterFromOneHub is the multi-cluster acceptance criterion
// end to end: two clusters registered into one hub, and the real kpctl binary's
// command tree asked for each of them by name.
//
// Everything below the command line is real — the hub's own route table, its
// API-key store, chi's path variables, the aggregator caches — and everything
// above it is the command a user types. That combination is the one a
// per-layer test cannot cover: fleet_test.go proves the hub answers two
// clusters differently, cluster_scope_test.go proves the flag is forwarded, and
// a disagreement between the two (kpctl reading `name` where the hub writes
// `cluster`, say) survives both while showing every user one cluster's capacity
// under another cluster's heading.
func TestKPCTLReadsEachClusterFromOneHub(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		},
		managedCluster("az1", "华北一区"),
		managedCluster("az2", "华东二区"),
	)
	subscribeCluster(t, h, "az1", "a100-8")
	subscribeCluster(t, h, "az2", "h800-8")
	srv := newTestServer(t, h)

	// A config file of its own: a developer's ~/.kubeport/config.yaml must not
	// decide which hub this test talks to.
	t.Setenv(ui.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))

	// Named by argument: `kpctl cluster capacity az1`.
	for _, tc := range []struct{ cluster, want, other string }{
		{"az1", "a100-8", "h800-8"},
		{"az2", "h800-8", "a100-8"},
	} {
		cluster, want, other := tc.cluster, tc.want, tc.other
		rows := capacityRows(t, srv.URL, "cluster", "capacity", cluster, "-o", "json")
		if len(rows) != 1 {
			t.Fatalf("cluster capacity %s: %d rows, want 1 (%+v)", cluster, len(rows), rows)
		}
		if rows[0].Cluster != cluster || rows[0].Flavor != want {
			t.Fatalf("cluster capacity %s: got cluster=%s flavor=%s, want %s/%s",
				cluster, rows[0].Cluster, rows[0].Flavor, cluster, want)
		}
		if rows[0].Flavor == other {
			t.Fatalf("cluster capacity %s returned %s, which belongs to the other cluster", cluster, other)
		}
	}

	// Named by flag: `kpctl --cluster az2 cluster capacity`, the form used when
	// a session is pinned to one cluster.
	rows := capacityRows(t, srv.URL, "cluster", "capacity", "--cluster", "az2", "-o", "json")
	if len(rows) != 1 || rows[0].Cluster != "az2" || rows[0].Flavor != "h800-8" {
		t.Fatalf("--cluster az2: %+v, want one az2/h800-8 row", rows)
	}

	// And with no selector at all the same hub answers for the whole fleet, so
	// the scoped answers above are a narrowing rather than a broken lookup.
	rows = capacityRows(t, srv.URL, "cluster", "capacity", "-o", "json")
	if len(rows) != 2 {
		t.Fatalf("fleet capacity: %d rows, want 2 (%+v)", len(rows), rows)
	}
	if rows[0].Cluster != "az1" || rows[1].Cluster != "az2" {
		t.Fatalf("fleet capacity clusters = %s,%s, want az1,az2", rows[0].Cluster, rows[1].Cluster)
	}
}

// capacityRow is one flattened table row, as kpctl renders it: exactly the
// fields a script reads out of `-o json`.
type capacityRow struct {
	Cluster   string `json:"cluster"`
	Pool      string `json:"pool"`
	Flavor    string `json:"flavor"`
	GPUType   string `json:"gpuType"`
	FreeGPU   int32  `json:"freeGPU"`
	Startable int32  `json:"startable"`
	Synced    bool   `json:"synced"`
}

// capacityRows runs one kpctl invocation against hubURL and returns the rows it
// printed, which is the output a script or an agent consumes.
func capacityRows(t *testing.T, hubURL string, args ...string) []capacityRow {
	t.Helper()
	root := cli.NewRoot(&ui.Attributes{})
	root.SetArgs(append(args, "--hub", hubURL, "--api-key", testSecret))

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	execErr := root.Execute()
	os.Stdout = stdout
	if closeErr := w.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if execErr != nil {
		t.Fatalf("kpctl %v: %v (stdout %s)", args, execErr, out)
	}

	var doc struct {
		Items []capacityRow `json:"items"`
		Total int           `json:"total"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("kpctl %v: decode %q: %v", args, out, err)
	}
	// total is the count the CLI computed for itself; a mismatch means the
	// rendered rows and the JSON disagree about what was answered.
	if doc.Total != len(doc.Items) {
		t.Fatalf("kpctl %v: total=%d but %d rows", args, doc.Total, len(doc.Items))
	}
	return doc.Items
}
