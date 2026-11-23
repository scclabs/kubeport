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
			TenantID:          "t-acme",
			Workspace:         "acme",
			Cluster:           "beijing",
			QueueID:           QueueID("acme", "h800-default"),
			Kind:              "TrainJob",
			Name:              name,
			DesiredGeneration: 1,
			SyncState:         SyncPending,
			ObservedPhase:     "Pending",
			ExternalLabels:    map[string]string{"order_id": "ord-1"},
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
	if page1.Items[0].ExternalLabels["order_id"] != "ord-1" {
		t.Fatalf("expected externalLabels to round-trip, got %+v", page1.Items[0].ExternalLabels)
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
	wl.ObservedPhase = "Failed"
	wl.DiagnosisCode = "NCCL_TIMEOUT"
	wl.TerminalAt = &doneAt
	if err := st.UpsertWorkload(ctx, wl); err != nil {
		t.Fatal(err)
	}

	expired, err := st.ListTerminalBefore(ctx, t0.Add(5*time.Minute), 10)
	if err != nil || len(expired) != 1 || expired[0].Name != "job-a" || expired[0].DiagnosisCode != "NCCL_TIMEOUT" {
		t.Fatalf("ListTerminalBefore = %+v, err=%v", expired, err)
	}
}

func TestMemoryStoreTenantsUsersPricingAndQueues(t *testing.T) {
	ctx := context.Background()
	st := NewMemory()

	if err := st.UpsertTenant(ctx, &TenantRecord{
		ID:                   "t-acme",
		Slug:                 "acme",
		DisplayName:          "Acme AI",
		Admins:               []string{"alice"},
		AllowedResourcePools: []string{"h800"},
		ExternalLabels:       map[string]string{"crm_id": "cust-88"},
	}); err != nil {
		t.Fatalf("upsert tenant: %v", err)
	}
	if err := st.UpsertTenant(ctx, &TenantRecord{
		ID:          "t-beta",
		Slug:        "beta",
		DisplayName: "Beta AI",
	}); err != nil {
		t.Fatalf("upsert beta tenant: %v", err)
	}

	bySlug, err := st.GetTenant(ctx, "acme")
	if err != nil || bySlug.ID != "t-acme" || bySlug.ExternalLabels["crm_id"] != "cust-88" || len(bySlug.Admins) != 1 || bySlug.Admins[0] != "alice" {
		t.Fatalf("GetTenant by slug = %+v, err=%v", bySlug, err)
	}
	allTenants, err := st.ListTenants(ctx, &TenantFilter{Status: TenantStatusActive})
	if err != nil || len(allTenants) != 2 {
		t.Fatalf("ListTenants active = %+v, err=%v", allTenants, err)
	}

	// Users CRUD and password hash preservation on update.
	if err := st.UpsertUser(ctx, &UserRecord{
		Username:     "alice",
		DisplayName:  "Alice",
		Email:        "alice@acme.io",
		Role:         UserRoleTenantAdmin,
		TenantID:     "acme",
		Workspaces:   []string{"acme-ml"},
		PasswordHash: "hash-v1",
	}); err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}
	if err := st.UpsertUser(ctx, &UserRecord{
		Username:    "alice",
		DisplayName: "Alice Updated",
		Role:        UserRoleTenantAdmin,
		TenantID:    "acme",
	}); err != nil {
		t.Fatalf("UpsertUser update: %v", err)
	}
	gotUser, err := st.GetUser(ctx, "alice")
	if err != nil || gotUser.DisplayName != "Alice Updated" || gotUser.PasswordHash != "hash-v1" || gotUser.Disabled {
		t.Fatalf("GetUser = %+v, err=%v", gotUser, err)
	}
	users, err := st.ListUsers(ctx, &UserFilter{TenantID: "acme", Role: UserRoleTenantAdmin})
	if err != nil || len(users) != 1 || users[0].Username != "alice" {
		t.Fatalf("ListUsers = %+v, err=%v", users, err)
	}
	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := st.GetUser(ctx, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetUser after delete err = %v, want ErrNotFound", err)
	}

	// Spec pricing CRUD.
	priceID := SpecPriceID("gpu.h800.8x", "h800", "gpu-hour")
	if err := st.UpsertSpecPrice(ctx, &SpecPriceRecord{
		InstanceType: "gpu.h800.8x",
		ResourcePool: "h800",
		Metric:       "gpu-hour",
		UnitPrice:    "18.5000",
		Currency:     "CNY",
		Description:  "H800 8x hourly rate",
	}); err != nil {
		t.Fatalf("UpsertSpecPrice: %v", err)
	}
	gotPrice, err := st.GetSpecPrice(ctx, priceID)
	if err != nil || gotPrice.UnitPrice != "18.5000" || gotPrice.Currency != "CNY" {
		t.Fatalf("GetSpecPrice = %+v, err=%v", gotPrice, err)
	}
	prices, err := st.ListSpecPrices(ctx, &SpecPriceFilter{InstanceType: "gpu.h800.8x"})
	if err != nil || len(prices) != 1 || prices[0].ID != priceID {
		t.Fatalf("ListSpecPrices = %+v, err=%v", prices, err)
	}
	if err := st.DeleteSpecPrice(ctx, priceID); err != nil {
		t.Fatalf("DeleteSpecPrice: %v", err)
	}
	if _, err := st.GetSpecPrice(ctx, priceID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSpecPrice after delete err = %v, want ErrNotFound", err)
	}

	// Queues under a workspace bind to specific clusters.
	if err := st.UpsertQueue(ctx, &QueueRecord{
		Workspace:      "acme",
		Name:           "bj-h800",
		Cluster:        "beijing",
		ResourcePool:   "h800",
		GuaranteedGPUs: 16,
		BurstGPUs:      32,
	}); err != nil {
		t.Fatalf("UpsertQueue: %v", err)
	}
	queues, err := st.ListQueues(ctx, "acme")
	if err != nil || len(queues) != 1 || queues[0].Cluster != "beijing" || queues[0].GuaranteedGPUs != 16 {
		t.Fatalf("ListQueues = %+v, err=%v", queues, err)
	}
	if err := st.DeleteQueue(ctx, "acme", "bj-h800"); err != nil {
		t.Fatalf("DeleteQueue: %v", err)
	}
	if _, err := st.GetQueue(ctx, "acme", "bj-h800"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetQueue after delete err = %v, want ErrNotFound", err)
	}
}

func TestMemoryStoreIdempotencyAndPureMetering(t *testing.T) {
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
		ID:             "m-1",
		TenantID:       "t-acme",
		Workspace:      "acme",
		Cluster:        "beijing",
		WorkloadUID:    "uid-1",
		WorkloadKind:   "TrainJob",
		InstanceType:   "gpu.h800.8x",
		ResourceType:   "gpu.h800",
		Metric:         "gpu-hour",
		Quantity:       "1.500000",
		UsageSeconds:   5400,
		ExternalLabels: map[string]string{"order_id": "ord-100"},
		WindowStart:    now.Add(-time.Hour),
		WindowEnd:      now,
		CreatedAt:      now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMeteringRecord(ctx, &MeteringRecord{
		ID:           "m-2",
		TenantID:     "t-acme",
		Workspace:    "acme-rl",
		Cluster:      "ningxia",
		WorkloadUID:  "uid-2",
		WorkloadKind: "DevBox",
		InstanceType: "gpu.4090.1x",
		ResourceType: "gpu.4090",
		Metric:       "gpu-hour",
		Quantity:     "2.000000",
		UsageSeconds: 7200,
		WindowStart:  now.Add(-time.Hour),
		WindowEnd:    now,
		CreatedAt:    now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	from := now.Add(-30 * time.Minute)
	recs, err := st.QueryMetering(ctx, "acme", &from, nil)
	if err != nil || len(recs) != 1 || recs[0].Quantity != "1.500000" || recs[0].InstanceType != "gpu.h800.8x" || recs[0].ExternalLabels["order_id"] != "ord-100" {
		t.Fatalf("QueryMetering = %+v, err=%v", recs, err)
	}

	// Cursor-paginated tenant pull returns all records for that tenant in order.
	page1, err := st.ListMeteringRecords(ctx, &MeteringFilter{
		TenantID: "t-acme",
		PageSize: 1,
	})
	if err != nil || page1.TotalSize != 2 || len(page1.Items) != 1 || page1.Items[0].ID != "m-1" || page1.NextPageToken == "" {
		t.Fatalf("ListMeteringRecords page1 = %+v, err=%v", page1, err)
	}
	page2, err := st.ListMeteringRecords(ctx, &MeteringFilter{
		TenantID:  "t-acme",
		PageSize:  1,
		PageToken: page1.NextPageToken,
	})
	if err != nil || len(page2.Items) != 1 || page2.Items[0].ID != "m-2" || page2.NextPageToken != "" {
		t.Fatalf("ListMeteringRecords page2 = %+v, err=%v", page2, err)
	}

	if !strings.Contains(SchemaSQL, "NUMERIC(20, 6)") {
		t.Fatal("SchemaSQL must declare NUMERIC(20, 6) for exact metering decimals")
	}
	if !strings.Contains(SchemaSQL, "CREATE TABLE IF NOT EXISTS users") || !strings.Contains(SchemaSQL, "CREATE TABLE IF NOT EXISTS spec_prices") {
		t.Fatal("SchemaSQL must declare users and spec_prices tables")
	}
	// metering_records table itself must remain pure physical metering without currency/amount columns.
	meteringDDLStart := strings.Index(SchemaSQL, "CREATE TABLE IF NOT EXISTS metering_records")
	if meteringDDLStart < 0 {
		t.Fatal("SchemaSQL missing metering_records table")
	}
	meteringDDLEnd := strings.Index(SchemaSQL[meteringDDLStart:], ");")
	meteringDDL := SchemaSQL[meteringDDLStart : meteringDDLStart+meteringDDLEnd]
	if strings.Contains(meteringDDL, "currency") || strings.Contains(meteringDDL, "amount") {
		t.Fatal("metering_records table must remain pure physical metering without pricing/currency columns")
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
