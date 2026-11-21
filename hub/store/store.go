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

// Package store provides the Hub control-plane persistence layer: workspaces,
// desired/observed workload intents (including permanent terminal archives),
// exact decimal metering records, and 24-hour idempotency keys.
//
// Production deployments back Store with a single PostgreSQL database via
// NewPostgres; local development and standalone tests run cleanly on NewMemory
// with identical semantics.
package store

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// SchemaSQL is the canonical PostgreSQL DDL applied on hub startup.
//
//go:embed schema.sql
var SchemaSQL string

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("store: not found")

// SyncState tracks convergence between the Hub's desired intent and the spoke cluster.
const (
	SyncPending  = "Pending"
	SyncSynced   = "Synced"
	SyncError    = "Error"
	SyncArchived = "Archived"
)

// WorkspaceRecord is the Hub's global metadata row for a tenant workspace.
type WorkspaceRecord struct {
	Name           string          `json:"name"`
	DisplayName    string          `json:"displayName,omitempty"`
	OwnerPrincipal string          `json:"ownerPrincipal,omitempty"`
	SpecJSON       json.RawMessage `json:"spec,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
}

// WorkloadRecord stores desired intent and observed status for one workload.
//
// Terminal workloads (Succeeded/Failed) remain here permanently after the
// Sync Engine garbage-collects their spoke CRD after the retention window.
type WorkloadRecord struct {
	ID                string          `json:"id"`
	Workspace         string          `json:"workspace"`
	Cluster           string          `json:"cluster"`
	Kind              string          `json:"kind"`
	Name              string          `json:"name"`
	DesiredGeneration int64           `json:"desiredGeneration"`
	SyncedGeneration  int64           `json:"syncedGeneration"`
	SyncState         string          `json:"syncState"`
	ObservedPhase     string          `json:"observedPhase"`
	SpecJSON          json.RawMessage `json:"spec,omitempty"`
	StatusJSON        json.RawMessage `json:"status,omitempty"`
	LastError         string          `json:"lastError,omitempty"`
	CreatedAt         time.Time       `json:"createdAt"`
	UpdatedAt         time.Time       `json:"updatedAt"`
	TerminalAt        *time.Time      `json:"terminalAt,omitempty"`
	Deleting          bool            `json:"deleting,omitempty"`
}

// WorkloadID builds the deterministic primary key for a workload record.
func WorkloadID(workspace, cluster, kind, name string) string {
	return fmt.Sprintf("%s/%s/%s/%s", workspace, cluster, kind, name)
}

// WorkloadFilter selects and paginates workload records.
type WorkloadFilter struct {
	Workspace string
	Cluster   string
	Kind      string
	Phase     string
	PageSize  int
	PageToken string
}

// WorkloadPage is one cursor-paginated page of workloads.
type WorkloadPage struct {
	Items         []WorkloadRecord `json:"items"`
	NextPageToken string           `json:"next_page_token,omitempty"`
	TotalSize     int              `json:"total_size"`
}

// MeteringRecord persists one immutable billing slice with exact decimal strings.
type MeteringRecord struct {
	ID          string    `json:"id"`
	Workspace   string    `json:"workspace"`
	Cluster     string    `json:"cluster"`
	Metric      string    `json:"metric"`
	Quantity    string    `json:"quantity"`
	Amount      string    `json:"amount,omitempty"`
	Currency    string    `json:"currency,omitempty"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	CreatedAt   time.Time `json:"createdAt"`
}

// IdempotencyRecord caches a mutating REST response for safe client retries.
type IdempotencyRecord struct {
	Scope        string    `json:"scope"`
	Key          string    `json:"key"`
	RequestHash  string    `json:"requestHash"`
	StatusCode   int       `json:"statusCode"`
	ResponseBody []byte    `json:"responseBody"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// Store is the single persistence contract for kp-hub.
type Store interface {
	UpsertWorkspace(ctx context.Context, ws *WorkspaceRecord) error
	GetWorkspace(ctx context.Context, name string) (*WorkspaceRecord, error)
	ListWorkspaces(ctx context.Context) ([]WorkspaceRecord, error)
	DeleteWorkspace(ctx context.Context, name string) error

	UpsertWorkload(ctx context.Context, wl *WorkloadRecord) error
	GetWorkload(ctx context.Context, id string) (*WorkloadRecord, error)
	ListWorkloads(ctx context.Context, f *WorkloadFilter) (WorkloadPage, error)
	DeleteWorkload(ctx context.Context, id string) error
	ListPendingSync(ctx context.Context, limit int) ([]WorkloadRecord, error)
	ListTerminalBefore(ctx context.Context, cutoff time.Time, limit int) ([]WorkloadRecord, error)

	UpsertMeteringRecord(ctx context.Context, rec *MeteringRecord) error
	QueryMetering(ctx context.Context, workspace string, from, to *time.Time) ([]MeteringRecord, error)

	GetIdempotency(ctx context.Context, scope, key string, now time.Time) (*IdempotencyRecord, error)
	SaveIdempotency(ctx context.Context, rec *IdempotencyRecord) error
	Close() error
}

// encodeOffset encodes a pagination offset as an opaque URL-safe cursor.
func encodeOffset(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

// decodeOffset decodes a cursor token into a non-negative offset.
func decodeOffset(token string) int {
	if token == "" {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0
	}
	s := string(raw)
	if len(s) < 3 || s[:2] != "o:" {
		return 0
	}
	n, err := strconv.Atoi(s[2:])
	if err != nil || n < 0 {
		return 0
	}
	return n
}
