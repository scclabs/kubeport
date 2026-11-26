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

// Package store defines the persistence contract for kubeport-cloud along with
// a PostgreSQL (pgxpool) implementation and an in-memory transactional store.
package store

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
)

//go:embed migrations/001_init.sql
var SchemaSQL string

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

const (
	EventProvisionPool = "provision_pool"
	EventRenewPool     = "resize_or_renew_pool"
	EventReleasePool   = "release_pool"

	OutboxPending = "pending"
	OutboxDone    = "done"
	OutboxDead    = "dead"
)

// ClusterRecord registers one single-cluster kp-apiserver managed by kubeport-cloud.
type ClusterRecord struct {
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName,omitempty"`
	APIURL      string    `json:"apiUrl"`
	Region      string    `json:"region,omitempty"`
	CAPEM       string    `json:"caPem,omitempty"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// WalletRecord holds one prepaid workspace or member sub-wallet balance.
type WalletRecord struct {
	ID                  string    `json:"id"`
	Workspace           string    `json:"workspace"`
	Owner               string    `json:"owner,omitempty"`
	Currency            string    `json:"currency"`
	Balance             string    `json:"balance"`
	LowBalanceThreshold string    `json:"lowBalanceThreshold,omitempty"`
	PurchaseLimit       string    `json:"purchaseLimit,omitempty"`
	Suspended           bool      `json:"suspended"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// WalletTransaction is one append-only ledger entry.
type WalletTransaction struct {
	ID            string    `json:"id"`
	EntryID       string    `json:"entryId"`
	WalletID      string    `json:"walletId"`
	Workspace     string    `json:"workspace"`
	Owner         string    `json:"owner,omitempty"`
	Type          string    `json:"type"` // credit | debit | refund
	Amount        string    `json:"amount"`
	Currency      string    `json:"currency"`
	BalanceBefore string    `json:"balanceBefore"`
	BalanceAfter  string    `json:"balanceAfter"`
	Reason        string    `json:"reason,omitempty"`
	Operator      string    `json:"operator,omitempty"`
	OrderRef      string    `json:"orderRef,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
}

// ApplyWalletInput mutates a wallet balance idempotently by EntryID.
type ApplyWalletInput struct {
	Workspace           string
	Owner               string
	Currency            string
	Type                string // credit | debit | refund | set
	Amount              string
	EntryID             string
	Reason              string
	Operator            string
	OrderRef            string
	AllowOverdraft      bool
	LowBalanceThreshold *string
	PurchaseLimit       *string
	Suspended           *bool
}

// CreateOrderInput captures parameters needed to atomically debit and enqueue a pool order.
type CreateOrderInput struct {
	Order         order.Record
	EntryID       string
	Operator      string
	Reason        string
	CheckLowLimit bool
}

// OutboxEvent represents one durable work item delivering commercial intent to a cluster.
type OutboxEvent struct {
	ID             int64          `json:"id"`
	EventType      string         `json:"eventType"`
	Cluster        string         `json:"cluster"`
	AggregateID    string         `json:"aggregateId"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Payload        map[string]any `json:"payload"`
	Attempts       int            `json:"attempts"`
	NextAttemptAt  time.Time      `json:"nextAttemptAt"`
	LastError      string         `json:"lastError,omitempty"`
	Status         string         `json:"status"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
}

// MeteringCursor persists pagination progress per cluster.
type MeteringCursor struct {
	Cluster       string     `json:"cluster"`
	NextPageToken string     `json:"nextPageToken"`
	LastWindowEnd *time.Time `json:"lastWindowEnd,omitempty"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// RawUsageRecord mirrors one physical UsageRecord pulled from a single cluster.
type RawUsageRecord struct {
	ID             int64             `json:"id,omitempty"`
	Cluster        string            `json:"cluster"`
	RecordID       string            `json:"recordId"`
	Workspace      string            `json:"workspace"`
	WorkloadKind   string            `json:"workloadKind,omitempty"`
	WorkloadName   string            `json:"workloadName,omitempty"`
	Metric         string            `json:"metric"`
	Quantity       string            `json:"quantity"`
	BilledQuantity string            `json:"billedQuantity,omitempty"`
	BillingMode    string            `json:"billingMode,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	ResourcePool   string            `json:"resourcePool,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
	WindowStart    time.Time         `json:"windowStart"`
	WindowEnd      *time.Time        `json:"windowEnd,omitempty"`
	PulledAt       time.Time         `json:"pulledAt"`
}

// BillingCharge records one rated cost slice derived from incremental physical usage.
type BillingCharge struct {
	ChargeKey     string    `json:"chargeKey"`
	Cluster       string    `json:"cluster"`
	RecordID      string    `json:"recordId"`
	Workspace     string    `json:"workspace"`
	Metric        string    `json:"metric"`
	DeltaQuantity string    `json:"deltaQuantity"`
	UnitPrice     string    `json:"unitPrice"`
	Amount        string    `json:"amount"`
	Currency      string    `json:"currency"`
	RuleID        string    `json:"ruleId,omitempty"`
	WalletTxID    string    `json:"walletTxId,omitempty"`
	ChargedAt     time.Time `json:"chargedAt"`
}

// WorkspaceSuspension tracks desired vs synced suspension state across clusters.
type WorkspaceSuspension struct {
	Workspace string    `json:"workspace"`
	Cluster   string    `json:"cluster"`
	Suspended bool      `json:"suspended"`
	Reason    string    `json:"reason,omitempty"`
	Synced    bool      `json:"synced"`
	LastError string    `json:"lastError,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Store abstracts kubeport-cloud persistence (PGStore for production, MemoryStore for tests/dev).
type Store interface {
	EnsureSchema(ctx context.Context) error
	Close()

	// Clusters.
	UpsertCluster(ctx context.Context, c ClusterRecord) (*ClusterRecord, error)
	GetCluster(ctx context.Context, name string) (*ClusterRecord, error)
	ListClusters(ctx context.Context) ([]ClusterRecord, error)
	DeleteCluster(ctx context.Context, name string) error

	// Users and API keys.
	UpsertUser(ctx context.Context, u auth.User) (*auth.User, error)
	GetUser(ctx context.Context, username string) (*auth.User, error)
	ListUsers(ctx context.Context, workspace, role string) ([]auth.User, error)
	DeleteUser(ctx context.Context, username string) error
	CreateAPIKey(ctx context.Context, k auth.APIKey) error
	LookupAPIKeyByHash(ctx context.Context, tokenHash string) (*auth.APIKey, error)
	ListAPIKeys(ctx context.Context, username string) ([]auth.APIKey, error)
	RevokeAPIKey(ctx context.Context, keyID string) error

	// Wallets.
	EnsureWallet(ctx context.Context, workspace, owner, currency string) (*WalletRecord, error)
	GetWallet(ctx context.Context, workspace, owner string) (*WalletRecord, error)
	ListWallets(ctx context.Context, workspace string) ([]WalletRecord, error)
	ApplyWalletEntry(ctx context.Context, in ApplyWalletInput) (*WalletRecord, *WalletTransaction, bool, error)
	TransferWallet(ctx context.Context, workspace, toOwner, amount, entryID, operator, reason string) (from, to *WalletRecord, err error)
	ListWalletTransactions(ctx context.Context, workspace, owner string, limit int) ([]WalletTransaction, error)

	// Pricing.
	UpsertPricingRule(ctx context.Context, r pricing.Rule) (*pricing.Rule, error)
	GetPricingRule(ctx context.Context, id string) (*pricing.Rule, error)
	ListPricingRules(ctx context.Context, metric, cluster, pool, instanceType string) ([]pricing.Rule, error)
	DeletePricingRule(ctx context.Context, id string) error

	// Resource pool orders & outbox.
	CreatePoolOrderWithDebit(ctx context.Context, in CreateOrderInput) (*order.Record, error)
	GetPoolOrder(ctx context.Context, workspace, id string) (*order.Record, error)
	ListPoolOrders(ctx context.Context, workspace string) ([]order.Record, error)
	RenewPoolOrderWithDebit(ctx context.Context, workspace, id string, addDays int32, addAmount, entryID, operator string) (*order.Record, error)
	CancelPoolOrderWithRefund(ctx context.Context, workspace, id, operator, reason string, now time.Time) (*order.Record, error)
	MarkPoolOrderActive(ctx context.Context, id string, allocatedNodes []string, startsAt, expiresAt time.Time) error
	MarkPoolOrderFailedAndRefund(ctx context.Context, id, reason string) error
	MarkPoolOrderExpired(ctx context.Context, id string) error
	ListActiveOrPendingOrders(ctx context.Context) ([]order.Record, error)

	// Outbox.
	ClaimDueOutboxEvents(ctx context.Context, now time.Time, limit int) ([]OutboxEvent, error)
	MarkOutboxDone(ctx context.Context, id int64) error
	MarkOutboxRetry(ctx context.Context, id int64, errMsg string, nextAttempt time.Time, dead bool) error

	// Metering & suspensions.
	GetMeteringCursor(ctx context.Context, cluster string) (*MeteringCursor, error)
	SaveMeteringCursor(ctx context.Context, c MeteringCursor) error
	IngestAndRateUsage(ctx context.Context, rec RawUsageRecord, rules []pricing.Rule) (*BillingCharge, error)
	ListUsageRecords(ctx context.Context, workspace, metric string, from, to *time.Time, limit int) ([]RawUsageRecord, error)
	ListBillingCharges(ctx context.Context, workspace string, from, to *time.Time, limit int) ([]BillingCharge, error)
	ListPendingSuspensions(ctx context.Context) ([]WorkspaceSuspension, error)
	ListWorkspaceSuspensions(ctx context.Context, workspace string) ([]WorkspaceSuspension, error)
	UpsertWorkspaceSuspension(ctx context.Context, s WorkspaceSuspension) error
	MarkSuspensionSynced(ctx context.Context, workspace, cluster string, suspended bool) error
	MarkSuspensionError(ctx context.Context, workspace, cluster, errMsg string) error

	// AI Gateway models, keys, token metering, and async settlements.
	UpsertAIModel(ctx context.Context, m AIModelRecord) (*AIModelRecord, error)
	GetAIModel(ctx context.Context, name string) (*AIModelRecord, error)
	ListAIModels(ctx context.Context, ownerWorkspace string, enabledOnly bool) ([]AIModelRecord, error)
	DeleteAIModel(ctx context.Context, name string) error

	CreateAIAPIKey(ctx context.Context, k AIAPIKeyRecord) error
	LookupAIAPIKeyByHash(ctx context.Context, tokenHash string) (*AIAPIKeyRecord, error)
	GetAIAPIKey(ctx context.Context, workspace, keyID string) (*AIAPIKeyRecord, error)
	ListAIAPIKeys(ctx context.Context, workspace string) ([]AIAPIKeyRecord, error)
	RevokeAIAPIKey(ctx context.Context, workspace, keyID string) error

	RecordAITokenUsageBatch(ctx context.Context, recs []AITokenUsageRecord) (int, error)
	ListAITokenUsage(ctx context.Context, filter AITokenUsageFilter) ([]AITokenUsageRecord, error)
	SumAIKeySpendSince(ctx context.Context, keyID string, since time.Time) (string, error)
	SettlePendingTokenUsage(ctx context.Context, force bool, now time.Time) ([]AITokenSettlement, error)
	ListAITokenSettlements(ctx context.Context, workspace string, limit int) ([]AITokenSettlement, error)
}
