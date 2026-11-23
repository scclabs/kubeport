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

// Package store provides the Hub control-plane persistence layer for both
// private deployments and public-cloud Layer 3 API integration: flat tenants,
// managed users (platform_admin / tenant_admin / user), per-spec pricing rules
// for usage statistics, workspaces, cluster-anchored routing queues,
// desired/observed workload intents (including terminal archives), raw
// physical metering records, and 24-hour idempotency keys.
//
// Production deployments back Store with a single PostgreSQL database via
// OpenPostgres; local development and single-cluster deployments without a
// database run cleanly on NewMemory with identical semantics.
package store

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// Tenant lifecycle statuses.
const (
	TenantStatusActive    = "ACTIVE"
	TenantStatusSuspended = "SUSPENDED"
)

// Managed Hub user roles.
const (
	UserRolePlatformAdmin = "platform_admin"
	UserRoleTenantAdmin   = "tenant_admin"
	UserRoleUser          = "user"
)

// TenantRecord models one organizational tenant (company, department, or team).
type TenantRecord struct {
	ID                   string            `json:"id"`
	Slug                 string            `json:"slug"`
	DisplayName          string            `json:"displayName,omitempty"`
	Admins               []string          `json:"admins,omitempty"`
	AllowedResourcePools []string          `json:"allowedResourcePools,omitempty"`
	AllowedStoragePools  []string          `json:"allowedStoragePools,omitempty"`
	Quota                json.RawMessage   `json:"quota,omitempty"`
	Status               string            `json:"status"`
	SuspendReason        string            `json:"suspendReason,omitempty"`
	ExternalLabels       map[string]string `json:"externalLabels,omitempty"`
	CreatedAt            time.Time         `json:"createdAt"`
	UpdatedAt            time.Time         `json:"updatedAt"`
}

// TenantFilter narrows ListTenants queries.
type TenantFilter struct {
	Status string
}

// UserRecord stores a managed Hub user account for private deployments and
// API-driven IAM. PasswordHash is strictly a bcrypt digest and is never
// emitted in JSON responses.
type UserRecord struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName,omitempty"`
	Email        string    `json:"email,omitempty"`
	Role         string    `json:"role"`
	TenantID     string    `json:"tenantId,omitempty"`
	Workspaces   []string  `json:"workspaces,omitempty"`
	Clusters     []string  `json:"clusters,omitempty"`
	Groups       []string  `json:"groups,omitempty"`
	PasswordHash string    `json:"-"`
	Disabled     bool      `json:"disabled,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// UserFilter narrows ListUsers queries.
type UserFilter struct {
	TenantID string
	Role     string
	Disabled *bool
}

// SpecPriceRecord defines the Hub reference unit price for one compute or
// storage specification, used to compute usage statistics and cost breakdowns.
type SpecPriceRecord struct {
	ID           string    `json:"id"`
	InstanceType string    `json:"instanceType"`
	ResourcePool string    `json:"resourcePool,omitempty"`
	Metric       string    `json:"metric"`
	UnitPrice    string    `json:"unitPrice"`
	Currency     string    `json:"currency"`
	Description  string    `json:"description,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// SpecPriceFilter narrows ListSpecPrices queries.
type SpecPriceFilter struct {
	InstanceType string
	ResourcePool string
	Metric       string
}

// SpecPriceID builds a deterministic identifier for one spec price entry.
func SpecPriceID(instanceType, resourcePool, metric string) string {
	it := strings.TrimSpace(instanceType)
	if it == "" {
		it = "*"
	}
	rp := strings.TrimSpace(resourcePool)
	m := strings.TrimSpace(metric)
	if rp == "" {
		return fmt.Sprintf("%s:%s", it, m)
	}
	return fmt.Sprintf("%s:%s:%s", rp, it, m)
}

// WorkspaceRecord is the Hub's global metadata row for a tenant workspace.
type WorkspaceRecord struct {
	Name           string            `json:"name"`
	TenantID       string            `json:"tenantId,omitempty"`
	DisplayName    string            `json:"displayName,omitempty"`
	OwnerPrincipal string            `json:"ownerPrincipal,omitempty"`
	SpecJSON       json.RawMessage   `json:"spec,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
	CreatedAt      time.Time         `json:"createdAt"`
	UpdatedAt      time.Time         `json:"updatedAt"`
}

// QueueRecord binds a named scheduling queue under a global Workspace to one
// physical spoke cluster and resource pool.
type QueueRecord struct {
	ID             string    `json:"id"`
	Workspace      string    `json:"workspace"`
	Name           string    `json:"name"`
	Cluster        string    `json:"cluster"`
	ResourcePool   string    `json:"resourcePool,omitempty"`
	GuaranteedGPUs int       `json:"guaranteedGpus,omitempty"`
	BurstGPUs      int       `json:"burstGpus,omitempty"`
	PriorityClass  string    `json:"priorityClass,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// QueueID builds the deterministic primary key for a workspace queue record.
func QueueID(workspace, name string) string {
	return fmt.Sprintf("%s/%s", workspace, name)
}

// WorkloadRecord stores desired intent and observed status for one workload.
//
// Terminal workloads (Succeeded/Failed) remain here permanently after the
// Sync Engine garbage-collects their spoke CRD after the retention window.
type WorkloadRecord struct {
	ID                string            `json:"id"`
	TenantID          string            `json:"tenantId,omitempty"`
	Workspace         string            `json:"workspace"`
	Cluster           string            `json:"cluster"`
	QueueID           string            `json:"queueId,omitempty"`
	Kind              string            `json:"kind"`
	Name              string            `json:"name"`
	DesiredGeneration int64             `json:"desiredGeneration"`
	SyncedGeneration  int64             `json:"syncedGeneration"`
	SyncState         string            `json:"syncState"`
	ObservedPhase     string            `json:"observedPhase"`
	DiagnosisCode     string            `json:"diagnosisCode,omitempty"`
	SpecJSON          json.RawMessage   `json:"spec,omitempty"`
	StatusJSON        json.RawMessage   `json:"status,omitempty"`
	ExternalLabels    map[string]string `json:"externalLabels,omitempty"`
	LastError         string            `json:"lastError,omitempty"`
	CreatedAt         time.Time         `json:"createdAt"`
	UpdatedAt         time.Time         `json:"updatedAt"`
	TerminalAt        *time.Time        `json:"terminalAt,omitempty"`
	Deleting          bool              `json:"deleting,omitempty"`
}

// WorkloadID builds the deterministic primary key for a workload record.
func WorkloadID(workspace, cluster, kind, name string) string {
	return fmt.Sprintf("%s/%s/%s/%s", workspace, cluster, kind, name)
}

// WorkloadFilter selects and paginates workload records.
type WorkloadFilter struct {
	TenantID  string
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

// MeteringRecord persists one immutable physical usage slice with exact decimal
// strings. Raw metering records stay pricing-free so Layer 3 public-cloud
// billing systems pull objective physical usage; Hub spec pricing is applied
// dynamically in usage statistics views (/v1/metering).
type MeteringRecord struct {
	ID             string            `json:"id"`
	TenantID       string            `json:"tenantId,omitempty"`
	Workspace      string            `json:"workspace"`
	Cluster        string            `json:"cluster"`
	WorkloadUID    string            `json:"workloadUid,omitempty"`
	WorkloadKind   string            `json:"workloadKind,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	ResourceType   string            `json:"resourceType,omitempty"`
	Metric         string            `json:"metric"`
	Quantity       string            `json:"quantity"`
	UsageSeconds   int64             `json:"usageSeconds,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
	WindowStart    time.Time         `json:"windowStart"`
	WindowEnd      time.Time         `json:"windowEnd"`
	CreatedAt      time.Time         `json:"createdAt"`
}

// MeteringFilter selects and cursor-paginates physical metering records for
// outbox-style consumption by Layer 3 public-cloud billing systems.
type MeteringFilter struct {
	TenantID  string
	Workspace string
	Cluster   string
	Metric    string
	From      *time.Time
	To        *time.Time
	PageSize  int
	PageToken string
}

// MeteringPage is one cursor-paginated page of physical metering records.
type MeteringPage struct {
	Items         []MeteringRecord `json:"items"`
	NextPageToken string           `json:"next_page_token,omitempty"`
	TotalSize     int              `json:"total_size"`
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
	UpsertTenant(ctx context.Context, tenant *TenantRecord) error
	GetTenant(ctx context.Context, idOrSlug string) (*TenantRecord, error)
	ListTenants(ctx context.Context, f *TenantFilter) ([]TenantRecord, error)
	DeleteTenant(ctx context.Context, id string) error

	UpsertUser(ctx context.Context, user *UserRecord) error
	GetUser(ctx context.Context, idOrUsername string) (*UserRecord, error)
	ListUsers(ctx context.Context, f *UserFilter) ([]UserRecord, error)
	DeleteUser(ctx context.Context, idOrUsername string) error

	UpsertSpecPrice(ctx context.Context, price *SpecPriceRecord) error
	GetSpecPrice(ctx context.Context, id string) (*SpecPriceRecord, error)
	ListSpecPrices(ctx context.Context, f *SpecPriceFilter) ([]SpecPriceRecord, error)
	DeleteSpecPrice(ctx context.Context, id string) error

	UpsertWorkspace(ctx context.Context, ws *WorkspaceRecord) error
	GetWorkspace(ctx context.Context, name string) (*WorkspaceRecord, error)
	ListWorkspaces(ctx context.Context) ([]WorkspaceRecord, error)
	DeleteWorkspace(ctx context.Context, name string) error

	UpsertQueue(ctx context.Context, q *QueueRecord) error
	GetQueue(ctx context.Context, workspace, name string) (*QueueRecord, error)
	ListQueues(ctx context.Context, workspace string) ([]QueueRecord, error)
	DeleteQueue(ctx context.Context, workspace, name string) error

	UpsertWorkload(ctx context.Context, wl *WorkloadRecord) error
	GetWorkload(ctx context.Context, id string) (*WorkloadRecord, error)
	ListWorkloads(ctx context.Context, f *WorkloadFilter) (WorkloadPage, error)
	DeleteWorkload(ctx context.Context, id string) error
	ListPendingSync(ctx context.Context, limit int) ([]WorkloadRecord, error)
	ListTerminalBefore(ctx context.Context, cutoff time.Time, limit int) ([]WorkloadRecord, error)

	UpsertMeteringRecord(ctx context.Context, rec *MeteringRecord) error
	QueryMetering(ctx context.Context, workspace string, from, to *time.Time) ([]MeteringRecord, error)
	ListMeteringRecords(ctx context.Context, f *MeteringFilter) (MeteringPage, error)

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

func cloneLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func marshalLabelsJSON(in map[string]string) string {
	if len(in) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func unmarshalLabelsJSON(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return nil
	}
	return m
}

func marshalStringsJSON(in []string) string {
	if len(in) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func unmarshalStringsJSON(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var s []string
	if err := json.Unmarshal(raw, &s); err != nil || len(s) == 0 {
		return nil
	}
	return s
}
