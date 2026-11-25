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
	"testing"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
)

func TestMemoryStoreTransactionalWalletOrderAndMetering(t *testing.T) {
	ctx := t.Context()
	st := NewMemoryStore()
	if _, err := st.UpsertCluster(ctx, ClusterRecord{Name: "bj1", APIURL: "http://127.0.0.1:8080", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, dup, err := st.ApplyWalletEntry(ctx, ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "1000.00", EntryID: "topup-1", Operator: "admin",
	}); err != nil || dup {
		t.Fatalf("credit err=%v dup=%v", err, dup)
	}

	// Order debit + outbox enqueue is atomic and idempotent.
	ord, err := st.CreatePoolOrderWithDebit(ctx, CreateOrderInput{
		Order: order.Record{
			ID: "ord-1", Workspace: "team-a", Cluster: "bj1", PoolName: "kp-ord-1",
			Mode: order.ModeDedicated, InstanceType: "gpu-h800-8x", NodeCount: 1, DurationDays: 1,
			Payer: order.PayerWorkspace, Currency: "CNY", UnitPrice: "1.00", TotalPrice: "192.00",
		},
		EntryID: "debit:ord-1", Operator: "alice", Reason: "order",
	})
	if err != nil {
		t.Fatalf("CreatePoolOrderWithDebit: %v", err)
	}
	w, _ := st.GetWallet(ctx, "team-a", "")
	if w.Balance != "808.00" {
		t.Fatalf("wallet balance = %s, want 808.00", w.Balance)
	}
	evs, _ := st.ClaimDueOutboxEvents(ctx, time.Now().UTC(), 10)
	if len(evs) != 1 || evs[0].EventType != EventProvisionPool || evs[0].AggregateID != ord.ID {
		t.Fatalf("unexpected outbox events: %+v", evs)
	}

	// Metering ingestion deduplicates repeated pulls of same record & extends incrementally.
	rules := []pricing.Rule{{ID: "r1", Metric: "gpu-hour", UnitPrice: "10.00", Currency: "CNY"}}
	rec := RawUsageRecord{
		Cluster: "bj1", RecordID: "ur-1", Workspace: "team-a", Metric: "gpu-hour",
		Quantity: "5", BillingMode: "elastic", WindowStart: time.Now().UTC(),
	}
	ch1, err := st.IngestAndRateUsage(ctx, rec, rules)
	if err != nil || ch1 == nil || ch1.Amount != "50.00" {
		t.Fatalf("first rating = %+v, err=%v", ch1, err)
	}
	chDup, err := st.IngestAndRateUsage(ctx, rec, rules)
	if err != nil || chDup != nil {
		t.Fatalf("duplicate pull must charge nothing, got %+v err=%v", chDup, err)
	}
	// Open window grows from 5 -> 8: only delta 3 should be rated (30.00).
	rec.Quantity = "8"
	ch2, err := st.IngestAndRateUsage(ctx, rec, rules)
	if err != nil || ch2 == nil || ch2.DeltaQuantity != "3" || ch2.Amount != "30.00" {
		t.Fatalf("incremental rating = %+v, err=%v", ch2, err)
	}
	w, _ = st.GetWallet(ctx, "team-a", "")
	if w.Balance != "728.00" {
		t.Fatalf("wallet after metering = %s, want 728.00", w.Balance)
	}
}
