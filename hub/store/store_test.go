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

package store

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMemoryStoreWorkloadsPaginationAndTerminalGC(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	for i, name := range []string{"job-a", "job-b", "job-c"} {
		rec := &WorkloadRecord{
			Workspace:         "acme",
			Cluster:           "beijing",
			Kind:              "TrainJob",
			Name:              name,
			DesiredGeneration: 1,
			SyncState:         SyncPending,
			ObservedPhase:     "Pending",
			CreatedAt:         t0.Add(time.Duration(i) * time.Minute),
			UpdatedAt:         t0.Add(time.Duration(i) * time.Minute),
		}
		if err := st.UpsertWorkload(ctx, rec); err != nil {
			t.Fatalf("UpsertWorkload %s: %v", name, err)
		}
	}

	page1, err := st.ListWorkloads(ctx, &WorkloadFilter{Workspace: "acme", Kind: "TrainJob", PageSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page1.TotalSize != 3 || len(page1.Items) != 2 || page1.NextPageToken == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	page2, err := st.ListWorkloads(ctx, &WorkloadFilter{Workspace: "acme", Kind: "TrainJob", PageSize: 2, PageToken: page1.NextPageToken})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.NextPageToken != "" {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	pending, err := st.ListPendingSync(ctx, 10)
	if err != nil || len(pending) != 3 {
		t.Fatalf("ListPendingSync = %d, err=%v", len(pending), err)
	}

	// Mark job-a synced and terminal at t0; cutoff t0+5m must select it.
	doneAt := t0
	wl, err := st.GetWorkload(ctx, WorkloadID("acme", "beijing", "TrainJob", "job-a"))
	if err != nil {
		t.Fatal(err)
	}
	wl.SyncState = SyncSynced
	wl.SyncedGeneration = 1
	wl.ObservedPhase = "Succeeded"
	wl.TerminalAt = &doneAt
	if err := st.UpsertWorkload(ctx, wl); err != nil {
		t.Fatal(err)
	}

	expired, err := st.ListTerminalBefore(ctx, t0.Add(5*time.Minute), 10)
	if err != nil || len(expired) != 1 || expired[0].Name != "job-a" {
		t.Fatalf("ListTerminalBefore = %+v, err=%v", expired, err)
	}
}

func TestMemoryStoreIdempotencyAndMetering(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	if err := st.SaveIdempotency(ctx, &IdempotencyRecord{
		Scope:        "POST:/v1/workspaces/acme/trainjobs",
		Key:          "idem-1",
		RequestHash:  "sha256:abc",
		StatusCode:   http.StatusCreated,
		ResponseBody: []byte(`{"name":"job-1"}`),
		ExpiresAt:    now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetIdempotency(ctx, "POST:/v1/workspaces/acme/trainjobs", "idem-1", now.Add(time.Hour))
	if err != nil || got.StatusCode != http.StatusCreated {
		t.Fatalf("GetIdempotency = %+v, err=%v", got, err)
	}
	if _, err := st.GetIdempotency(ctx, "POST:/v1/workspaces/acme/trainjobs", "idem-1", now.Add(25*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired idempotency key should return ErrNotFound, got %v", err)
	}

	if err := st.UpsertMeteringRecord(ctx, &MeteringRecord{
		ID:          "m-1",
		Workspace:   "acme",
		Cluster:     "beijing",
		Metric:      "gpu_hours",
		Quantity:    "1.500000",
		Amount:      "3.750000",
		Currency:    "USD",
		WindowStart: now.Add(-time.Hour),
		WindowEnd:   now,
	}); err != nil {
		t.Fatal(err)
	}
	from := now.Add(-30 * time.Minute)
	recs, err := st.QueryMetering(ctx, "acme", &from, nil)
	if err != nil || len(recs) != 1 || recs[0].Quantity != "1.500000" {
		t.Fatalf("QueryMetering = %+v, err=%v", recs, err)
	}
	if !strings.Contains(SchemaSQL, "NUMERIC(20, 6)") {
		t.Fatal("SchemaSQL must declare NUMERIC(20, 6) for exact billing decimals")
	}
	if !strings.Contains(SchemaSQL, "synced_generation < desired_generation") {
		t.Fatal("idx_workloads_pending_sync must include synced_generation < desired_generation")
	}

	// Empty ListWorkloads must return non-nil slice so JSON marshals as [] not null.
	emptyPage, err := st.ListWorkloads(ctx, &WorkloadFilter{Workspace: "nobody"})
	if err != nil || emptyPage.Items == nil || len(emptyPage.Items) != 0 {
		t.Fatalf("empty ListWorkloads = %+v, err=%v", emptyPage, err)
	}

	// Expired idempotency entries are evicted when new entries are saved.
	_ = st.SaveIdempotency(ctx, &IdempotencyRecord{
		Scope: "s", Key: "old", RequestHash: "h", StatusCode: 200,
		ExpiresAt: time.Now().Add(-time.Hour),
	})
	_ = st.SaveIdempotency(ctx, &IdempotencyRecord{
		Scope: "s", Key: "fresh", RequestHash: "h", StatusCode: 200,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if len(st.idempotency) != 1 {
		t.Fatalf("expected expired idempotency key to be evicted, map len = %d", len(st.idempotency))
	}
}
