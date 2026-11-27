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
			ID: "ord-1", Workspace: "team-a", Cluster: "bj1",
			InstanceType: "gpu-h800-8x", NodeCount: 1, DurationDays: 1,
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

	// Free / subscription billing modes never charge the wallet.
	chFree, err := st.IngestAndRateUsage(ctx, RawUsageRecord{
		Cluster: "bj1", RecordID: "ur-free", Workspace: "team-a", Metric: "gpu-hour",
		Quantity: "4", BillingMode: "free", WindowStart: time.Now().UTC(),
	}, rules)
	if err != nil || chFree != nil {
		t.Fatalf("free billingMode must charge nothing, got %+v err=%v", chFree, err)
	}
	chSub, err := st.IngestAndRateUsage(ctx, RawUsageRecord{
		Cluster: "bj1", RecordID: "ur-sub", Workspace: "team-a", Metric: "gpu-hour",
		Quantity: "6", BillingMode: "subscription", WindowStart: time.Now().UTC(),
	}, rules)
	if err != nil || chSub != nil {
		t.Fatalf("subscription billingMode must charge nothing, got %+v err=%v", chSub, err)
	}
	w, _ = st.GetWallet(ctx, "team-a", "")
	if w.Balance != "728.00" {
		t.Fatalf("wallet after free/subscription metering = %s, want 728.00", w.Balance)
	}
}

func TestMemoryStoreAITokenUsageAccumulationAndSettlement(t *testing.T) {
	ctx := t.Context()
	st := NewMemoryStore()
	if _, _, _, err := st.ApplyWalletEntry(ctx, ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "10.00", EntryID: "topup-ai-main", Operator: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferWallet(ctx, "team-a", "alice", "2.00", "xfer-alice", "lead", "subbudget"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	// Record 4 micro-cost requests ($0.001 each = 0.004 < 0.01 threshold) + idempotent replay.
	var micro []AITokenUsageRecord
	for i := range 4 {
		micro = append(micro, AITokenUsageRecord{
			RequestID:   "req-micro-" + string(rune('a'+i)),
			Workspace:   "team-a",
			WalletOwner: "alice",
			KeyID:       "k-alice",
			Model:       "qwen-72b",
			BillingMode: AIBillingModeToken,
			TotalTokens: 1000,
			CostAmount:  "0.001000",
			Currency:    "CNY",
			CreatedAt:   now,
		})
	}
	ins, err := st.RecordAITokenUsageBatch(ctx, micro)
	if err != nil || ins != 4 {
		t.Fatalf("first insert = %d, err=%v", ins, err)
	}
	// Replay must insert 0 duplicates.
	dupIns, err := st.RecordAITokenUsageBatch(ctx, micro)
	if err != nil || dupIns != 0 {
		t.Fatalf("duplicate batch insert = %d, err=%v", dupIns, err)
	}

	// Non-forced settlement skips sub-cent accumulation (0.004000 rounds to 0.00).
	settled, err := st.SettlePendingTokenUsage(ctx, false, now)
	if err != nil || len(settled) != 0 {
		t.Fatalf("expected sub-cent defer, got settled=%+v err=%v", settled, err)
	}

	// Add 6 more micro-requests -> total 0.010000 -> settles 0.01 against alice's sub-wallet.
	var more []AITokenUsageRecord
	for i := range 6 {
		more = append(more, AITokenUsageRecord{
			RequestID:   "req-micro2-" + string(rune('a'+i)),
			Workspace:   "team-a",
			WalletOwner: "alice",
			KeyID:       "k-alice",
			Model:       "qwen-72b",
			BillingMode: AIBillingModeToken,
			TotalTokens: 1000,
			CostAmount:  "0.001000",
			Currency:    "CNY",
			CreatedAt:   now.Add(time.Second),
		})
	}
	if _, err := st.RecordAITokenUsageBatch(ctx, more); err != nil {
		t.Fatal(err)
	}

	// Also add a dedicated zero-cost usage row -> settles as free without wallet debit.
	if _, err := st.RecordAITokenUsageBatch(ctx, []AITokenUsageRecord{{
		RequestID:   "req-dedicated-1",
		Workspace:   "team-a",
		KeyID:       "k-team",
		Model:       "qwen-dedicated",
		BillingMode: AIBillingModeDedicated,
		TotalTokens: 5000,
		CostAmount:  "0.000000",
		Currency:    "CNY",
		CreatedAt:   now,
	}}); err != nil {
		t.Fatal(err)
	}

	settled, err = st.SettlePendingTokenUsage(ctx, false, now.Add(2*time.Second))
	if err != nil || len(settled) != 2 {
		t.Fatalf("expected 2 settlements (dedicated + alice paid), got %+v err=%v", settled, err)
	}
	aliceW, _ := st.GetWallet(ctx, "team-a", "alice")
	if aliceW.Balance != "1.99" {
		t.Fatalf("alice sub-wallet after 10*0.001 settlement = %s, want 1.99", aliceW.Balance)
	}
	mainW, _ := st.GetWallet(ctx, "team-a", "")
	if mainW.Balance != "8.00" {
		t.Fatalf("main wallet must stay 8.00, got %s", mainW.Balance)
	}
	spend, err := st.SumAIKeySpendSince(ctx, "k-alice", now.Add(-time.Minute))
	if err != nil || spend != "0.010000" {
		t.Fatalf("SumAIKeySpendSince = %q, err=%v", spend, err)
	}
}
