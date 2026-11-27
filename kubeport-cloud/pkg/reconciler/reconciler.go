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

// Package reconciler runs kubeport-cloud's durable outbox delivery, order
// convergence/expiry, workspace balance suspension sync, and metering pull/rating.
package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

const (
	defaultMaxOutboxAttempts = 12
	defaultLoopInterval      = 15 * time.Second
)

// Reconciler drives background eventual consistency between PostgreSQL/Store and clusters.
type Reconciler struct {
	Store           store.Store
	Client          *clusterclient.Client
	Log             *slog.Logger
	Now             func() time.Time
	OnWalletSettled func(workspace, owner string)
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *Reconciler) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Start runs background outbox, order convergence, suspension sync, and metering pull loops until ctx is cancelled.
func (r *Reconciler) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultLoopInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		r.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Step executes one full deterministic reconciliation pass (also invoked directly by tests).
func (r *Reconciler) Step(ctx context.Context) {
	if err := r.ReconcileOutbox(ctx); err != nil {
		r.log().Warn("cloud reconciler outbox pass", "err", err)
	}
	if err := r.ReconcileOrders(ctx); err != nil {
		r.log().Warn("cloud reconciler orders pass", "err", err)
	}
	if err := r.ReconcileAITokenBilling(ctx); err != nil {
		r.log().Warn("cloud reconciler ai token billing pass", "err", err)
	}
	if err := r.ReconcileSuspensions(ctx); err != nil {
		r.log().Warn("cloud reconciler suspensions pass", "err", err)
	}
	if err := r.ReconcileMetering(ctx); err != nil {
		r.log().Warn("cloud reconciler metering pass", "err", err)
	}
}

// ReconcileOutbox delivers pending outbox events to target single-cluster kp-apiserver instances.
func (r *Reconciler) ReconcileOutbox(ctx context.Context) error {
	now := r.now()
	events, err := r.Store.ClaimDueOutboxEvents(ctx, now, 32)
	if err != nil {
		return err
	}
	for i := range events {
		ev := &events[i]
		cluster, err := r.Store.GetCluster(ctx, ev.Cluster)
		if err != nil {
			backoff := retryBackoff(ev.Attempts, now)
			dead := ev.Attempts+1 >= defaultMaxOutboxAttempts
			_ = r.Store.MarkOutboxRetry(ctx, ev.ID, err.Error(), backoff, dead)
			continue
		}
		if err := r.deliverOutboxEvent(ctx, cluster, ev); err != nil {
			var ae *clusterclient.APIError
			permanent4xx := errors.As(err, &ae) && !ae.Retryable && ae.Status >= 400 && ae.Status < 500
			if permanent4xx && ev.EventType == store.EventProvisionPool {
				_ = r.Store.MarkPoolOrderFailedAndRefund(ctx, ev.AggregateID, err.Error())
				_ = r.Store.MarkOutboxDone(ctx, ev.ID)
				continue
			}
			backoff := retryBackoff(ev.Attempts, now)
			dead := ev.Attempts+1 >= defaultMaxOutboxAttempts
			_ = r.Store.MarkOutboxRetry(ctx, ev.ID, err.Error(), backoff, dead)
			continue
		}
		if err := r.Store.MarkOutboxDone(ctx, ev.ID); err != nil {
			return err
		}
	}
	return nil
}

func retryBackoff(attempts int, now time.Time) time.Time {
	sec := 2 << min(attempts, 6)
	return now.Add(time.Duration(sec) * time.Second)
}

func (r *Reconciler) deliverOutboxEvent(ctx context.Context, cluster *store.ClusterRecord, ev *store.OutboxEvent) error {
	switch ev.EventType {
	case store.EventProvisionPool, store.EventRenewPool:
		ord, err := r.Store.GetPoolOrder(ctx, "", ev.AggregateID)
		if err != nil {
			return err
		}
		if ord.Phase == order.PhaseCancelled || ord.Phase == order.PhaseFailed || ord.Phase == order.PhaseExpired {
			return nil
		}
		return r.Client.EnsureOrderWorkspaceQuota(ctx, cluster, ord, ev.IdempotencyKey)
	case store.EventReleasePool:
		workspace, _ := ev.Payload["workspace"].(string)
		orderID, _ := ev.Payload["orderId"].(string)
		if orderID == "" {
			orderID = ev.AggregateID
		}
		if workspace == "" && orderID != "" {
			if ord, err := r.Store.GetPoolOrder(ctx, "", orderID); err == nil {
				workspace = ord.Workspace
			}
		}
		if workspace == "" || orderID == "" {
			return nil
		}
		return r.Client.ReleaseOrderWorkspaceQuota(ctx, cluster, workspace, orderID, ev.IdempotencyKey)
	default:
		return fmt.Errorf("unknown outbox event type %q", ev.EventType)
	}
}

// ReconcileOrders converges Provisioning orders against live cluster Workspace computeQuotas,
// fails and refunds capacity failures, and expires finished Active orders.
func (r *Reconciler) ReconcileOrders(ctx context.Context) error {
	orders, err := r.Store.ListActiveOrPendingOrders(ctx)
	if err != nil {
		return err
	}
	now := r.now()
	for i := range orders {
		ord := &orders[i]
		if ord.Phase == order.PhaseActive {
			if ord.ExpiresAt != nil && !now.Before(*ord.ExpiresAt) {
				_ = r.Store.MarkPoolOrderExpired(ctx, ord.ID)
			}
			continue
		}
		cluster, err := r.Store.GetCluster(ctx, ord.Cluster)
		if err != nil {
			continue
		}
		ws, st, err := r.Client.GetWorkspace(ctx, cluster, ord.Workspace)
		if err != nil {
			if st == 404 {
				continue
			}
			continue
		}
		failed := false
		for _, cond := range ws.Status.Conditions {
			if cond.Status == metav1.ConditionFalse &&
				(cond.Reason == "InsufficientCapacity" || cond.Reason == "InvalidQuota") {
				_ = r.Store.MarkPoolOrderFailedAndRefund(ctx, ord.ID, cond.Message)
				failed = true
				break
			}
		}
		if failed {
			continue
		}
		if ws.Status.Phase == "Invalid" {
			_ = r.Store.MarkPoolOrderFailedAndRefund(ctx, ord.ID, "cluster rejected workspace quota configuration")
			continue
		}
		grants := clusterclient.ParseCloudOrderGrants(ws)
		if _, granted := grants[ord.ID]; granted && (ws.Status.Phase == "Running" || ws.Status.Phase == "") {
			exp := now.Add(time.Duration(ord.DurationDays) * 24 * time.Hour)
			_ = r.Store.MarkPoolOrderActive(ctx, ord.ID, nil, now, exp)
		}
	}
	return nil
}

// ReconcileSuspensions pushes pending Workspace :suspend/:unsuspend actions to target clusters.
func (r *Reconciler) ReconcileSuspensions(ctx context.Context) error {
	pending, err := r.Store.ListPendingSuspensions(ctx)
	if err != nil {
		return err
	}
	for i := range pending {
		s := &pending[i]
		cluster, err := r.Store.GetCluster(ctx, s.Cluster)
		if err != nil {
			_ = r.Store.MarkSuspensionError(ctx, s.Workspace, s.Cluster, err.Error())
			continue
		}
		idem := fmt.Sprintf("suspend:%s:%s:%v", s.Cluster, s.Workspace, s.Suspended)
		if err := r.Client.SuspendWorkspace(ctx, cluster, s.Workspace, s.Suspended, idem); err != nil {
			_ = r.Store.MarkSuspensionError(ctx, s.Workspace, s.Cluster, err.Error())
			continue
		}
		_ = r.Store.MarkSuspensionSynced(ctx, s.Workspace, s.Cluster, s.Suspended)
	}
	return nil
}

// ReconcileMetering pulls physical /v1/metering/records from all enabled clusters
// and deduplicates + rates elastic/spot deltas incrementally against pricing_rules.
func (r *Reconciler) ReconcileMetering(ctx context.Context) error {
	clusters, err := r.Store.ListClusters(ctx)
	if err != nil {
		return err
	}
	rules, err := r.Store.ListPricingRules(ctx, "", "", "", "")
	if err != nil {
		return err
	}
	for i := range clusters {
		c := &clusters[i]
		if !c.Enabled {
			continue
		}
		cursor, err := r.Store.GetMeteringCursor(ctx, c.Name)
		if err != nil {
			return err
		}
		pageToken := cursor.NextPageToken
		for range 10 { // bound pages per tick so one cluster never starves others
			page, err := r.Client.FetchMeteringRecords(ctx, c, pageToken, 200)
			if err != nil {
				r.log().Warn("metering pull failed", "cluster", c.Name, "err", err)
				break
			}
			for j := range page.Items {
				it := &page.Items[j]
				rec := store.RawUsageRecord{
					Cluster:        c.Name,
					RecordID:       it.ID,
					Workspace:      it.Workspace,
					WorkloadKind:   it.WorkloadKind,
					WorkloadName:   it.WorkloadName,
					Metric:         it.Metric,
					Quantity:       it.Quantity,
					BillingMode:    it.BillingMode,
					InstanceType:   it.InstanceType,
					ResourcePool:   it.ResourcePool,
					ExternalLabels: it.ExternalLabels,
					WindowStart:    it.WindowStart,
					WindowEnd:      it.WindowEnd,
					PulledAt:       r.now(),
				}
				if _, err := r.Store.IngestAndRateUsage(ctx, rec, rules); err != nil {
					r.log().Warn("metering rate error", "cluster", c.Name, "record", it.ID, "err", err)
				}
				if it.WindowEnd != nil && (cursor.LastWindowEnd == nil || it.WindowEnd.After(*cursor.LastWindowEnd)) {
					we := *it.WindowEnd
					cursor.LastWindowEnd = &we
				}
			}
			cursor.NextPageToken = page.NextPageToken
			_ = r.Store.SaveMeteringCursor(ctx, *cursor)
			if page.NextPageToken == "" {
				// Next cycle re-scans from start to capture open-window monotonic growth;
				// IngestAndRateUsage deduplicates via (cluster, record_id) + billed_quantity.
				break
			}
			pageToken = page.NextPageToken
		}
	}
	return nil
}

// ReconcileAITokenBilling settles pending AI token usage batches into workspace wallets,
// invalidates cached wallet balances, and queues workspace suspension if a main wallet hits zero.
func (r *Reconciler) ReconcileAITokenBilling(ctx context.Context) error {
	settlements, err := r.Store.SettlePendingTokenUsage(ctx, false, r.now())
	if err != nil {
		return err
	}
	for _, st := range settlements {
		if r.OnWalletSettled != nil {
			r.OnWalletSettled(st.Workspace, st.WalletOwner)
		}
		if st.WalletOwner != "" {
			continue
		}
		w, err := r.Store.GetWallet(ctx, st.Workspace, "")
		if err != nil {
			continue
		}
		bal, parseErr := wallet.Parse(w.Balance)
		if parseErr != nil {
			continue
		}
		if bal.Sign() > 0 && !w.Suspended {
			continue
		}
		clusters, err := r.Store.ListClusters(ctx)
		if err != nil {
			continue
		}
		for _, cl := range clusters {
			if !cl.Enabled {
				continue
			}
			_ = r.Store.UpsertWorkspaceSuspension(ctx, store.WorkspaceSuspension{
				Workspace: st.Workspace,
				Cluster:   cl.Name,
				Suspended: true,
				Reason:    "insufficient wallet balance after AI token settlement",
				Synced:    false,
			})
		}
	}
	return nil
}
