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
	"sort"
	"strings"
	"sync"
	"time"
)

// MemoryStore is an in-process Store implementation used when --database-url
// is unset (local development, single-cluster runs, and unit tests).
type MemoryStore struct {
	mu          sync.RWMutex
	tenants     map[string]TenantRecord
	users       map[string]UserRecord
	specPrices  map[string]SpecPriceRecord
	workspaces  map[string]WorkspaceRecord
	queues      map[string]QueueRecord
	workloads   map[string]WorkloadRecord
	metering    map[string]MeteringRecord
	idempotency map[string]IdempotencyRecord
}

// NewMemory creates an empty in-memory Store.
func NewMemory() *MemoryStore {
	return &MemoryStore{
		tenants:     map[string]TenantRecord{},
		users:       map[string]UserRecord{},
		specPrices:  map[string]SpecPriceRecord{},
		workspaces:  map[string]WorkspaceRecord{},
		queues:      map[string]QueueRecord{},
		workloads:   map[string]WorkloadRecord{},
		metering:    map[string]MeteringRecord{},
		idempotency: map[string]IdempotencyRecord{},
	}
}

func (m *MemoryStore) UpsertTenant(_ context.Context, tenant *TenantRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *tenant
	if rec.ID == "" {
		rec.ID = rec.Slug
	}
	if rec.Slug == "" {
		rec.Slug = rec.ID
	}
	if rec.Status == "" {
		rec.Status = TenantStatusActive
	}
	if existing, ok := m.tenants[rec.ID]; ok && !existing.CreatedAt.IsZero() {
		rec.CreatedAt = existing.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	rec.Admins = cloneStrings(rec.Admins)
	rec.AllowedResourcePools = cloneStrings(rec.AllowedResourcePools)
	rec.AllowedStoragePools = cloneStrings(rec.AllowedStoragePools)
	rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
	m.tenants[rec.ID] = rec
	return nil
}

func (m *MemoryStore) GetTenant(_ context.Context, idOrSlug string) (*TenantRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rec, ok := m.tenants[idOrSlug]; ok {
		return cloneTenant(&rec), nil
	}
	for id := range m.tenants {
		rec := m.tenants[id]
		if rec.Slug == idOrSlug {
			return cloneTenant(&rec), nil
		}
	}
	return nil, ErrNotFound
}

func cloneTenant(rec *TenantRecord) *TenantRecord {
	cp := *rec
	cp.Admins = cloneStrings(rec.Admins)
	cp.AllowedResourcePools = cloneStrings(rec.AllowedResourcePools)
	cp.AllowedStoragePools = cloneStrings(rec.AllowedStoragePools)
	cp.ExternalLabels = cloneLabels(rec.ExternalLabels)
	return &cp
}

func (m *MemoryStore) ListTenants(_ context.Context, f *TenantFilter) ([]TenantRecord, error) {
	if f == nil {
		f = &TenantFilter{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TenantRecord, 0, len(m.tenants))
	for id := range m.tenants {
		rec := m.tenants[id]
		if f.Status != "" && rec.Status != f.Status {
			continue
		}
		out = append(out, *cloneTenant(&rec))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) DeleteTenant(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tenants[id]; ok {
		delete(m.tenants, id)
		return nil
	}
	for k := range m.tenants {
		if m.tenants[k].Slug == id {
			delete(m.tenants, k)
			break
		}
	}
	return nil
}

// ---- Users ------------------------------------------------------------------

func cloneUser(rec *UserRecord) *UserRecord {
	cp := *rec
	cp.Workspaces = cloneStrings(rec.Workspaces)
	cp.Clusters = cloneStrings(rec.Clusters)
	cp.Groups = cloneStrings(rec.Groups)
	return &cp
}

func (m *MemoryStore) UpsertUser(_ context.Context, user *UserRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *user
	rec.Username = strings.ToLower(strings.TrimSpace(rec.Username))
	if rec.ID == "" {
		rec.ID = rec.Username
	} else {
		rec.ID = strings.ToLower(strings.TrimSpace(rec.ID))
	}
	if rec.Username == "" {
		rec.Username = rec.ID
	}
	if rec.Role == "" {
		rec.Role = UserRoleUser
	}
	if existing, ok := m.users[rec.ID]; ok {
		if !existing.CreatedAt.IsZero() {
			rec.CreatedAt = existing.CreatedAt
		}
		if rec.PasswordHash == "" {
			rec.PasswordHash = existing.PasswordHash
		}
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	rec.Workspaces = cloneStrings(rec.Workspaces)
	rec.Clusters = cloneStrings(rec.Clusters)
	rec.Groups = cloneStrings(rec.Groups)
	m.users[rec.ID] = rec
	return nil
}

func (m *MemoryStore) GetUser(_ context.Context, idOrUsername string) (*UserRecord, error) {
	norm := strings.ToLower(strings.TrimSpace(idOrUsername))
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rec, ok := m.users[norm]; ok {
		return cloneUser(&rec), nil
	}
	for id := range m.users {
		rec := m.users[id]
		if strings.EqualFold(rec.Username, norm) {
			return cloneUser(&rec), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListUsers(_ context.Context, f *UserFilter) ([]UserRecord, error) {
	if f == nil {
		f = &UserFilter{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]UserRecord, 0, len(m.users))
	for id := range m.users {
		rec := m.users[id]
		if f.TenantID != "" && rec.TenantID != f.TenantID {
			continue
		}
		if f.Role != "" && rec.Role != f.Role {
			continue
		}
		if f.Disabled != nil && rec.Disabled != *f.Disabled {
			continue
		}
		out = append(out, *cloneUser(&rec))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Username < out[j].Username
	})
	return out, nil
}

func (m *MemoryStore) DeleteUser(_ context.Context, idOrUsername string) error {
	norm := strings.ToLower(strings.TrimSpace(idOrUsername))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[norm]; ok {
		delete(m.users, norm)
		return nil
	}
	for k := range m.users {
		if strings.EqualFold(m.users[k].Username, norm) {
			delete(m.users, k)
			break
		}
	}
	return nil
}

// ---- Spec Prices ------------------------------------------------------------

func (m *MemoryStore) UpsertSpecPrice(_ context.Context, price *SpecPriceRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *price
	rec.InstanceType = strings.TrimSpace(rec.InstanceType)
	if rec.InstanceType == "" {
		rec.InstanceType = "*"
	}
	rec.ResourcePool = strings.TrimSpace(rec.ResourcePool)
	rec.Metric = strings.TrimSpace(rec.Metric)
	if rec.Currency == "" {
		rec.Currency = "CNY"
	}
	if rec.ID == "" {
		rec.ID = SpecPriceID(rec.InstanceType, rec.ResourcePool, rec.Metric)
	}
	if existing, ok := m.specPrices[rec.ID]; ok && !existing.CreatedAt.IsZero() {
		rec.CreatedAt = existing.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	m.specPrices[rec.ID] = rec
	return nil
}

func (m *MemoryStore) GetSpecPrice(_ context.Context, id string) (*SpecPriceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.specPrices[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	return &cp, nil
}

func (m *MemoryStore) ListSpecPrices(_ context.Context, f *SpecPriceFilter) ([]SpecPriceRecord, error) {
	if f == nil {
		f = &SpecPriceFilter{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SpecPriceRecord, 0, len(m.specPrices))
	for id := range m.specPrices {
		rec := m.specPrices[id]
		if f.InstanceType != "" && rec.InstanceType != f.InstanceType {
			continue
		}
		if f.ResourcePool != "" && rec.ResourcePool != f.ResourcePool {
			continue
		}
		if f.Metric != "" && rec.Metric != f.Metric {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].InstanceType != out[j].InstanceType {
			return out[i].InstanceType < out[j].InstanceType
		}
		if out[i].ResourcePool != out[j].ResourcePool {
			return out[i].ResourcePool < out[j].ResourcePool
		}
		return out[i].Metric < out[j].Metric
	})
	return out, nil
}

func (m *MemoryStore) DeleteSpecPrice(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.specPrices, id)
	return nil
}

// ---- Workspaces -------------------------------------------------------------

func (m *MemoryStore) UpsertWorkspace(_ context.Context, ws *WorkspaceRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *ws
	if existing, ok := m.workspaces[rec.Name]; ok && !existing.CreatedAt.IsZero() {
		rec.CreatedAt = existing.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
	m.workspaces[rec.Name] = rec
	return nil
}

func (m *MemoryStore) GetWorkspace(_ context.Context, name string) (*WorkspaceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.workspaces[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	cp.ExternalLabels = cloneLabels(rec.ExternalLabels)
	return &cp, nil
}

func (m *MemoryStore) ListWorkspaces(_ context.Context) ([]WorkspaceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceRecord, 0, len(m.workspaces))
	for name := range m.workspaces {
		rec := m.workspaces[name]
		rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) DeleteWorkspace(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.workspaces, name)
	return nil
}

// ---- Queues -----------------------------------------------------------------

func (m *MemoryStore) UpsertQueue(_ context.Context, q *QueueRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *q
	if rec.ID == "" {
		rec.ID = QueueID(rec.Workspace, rec.Name)
	}
	if existing, ok := m.queues[rec.ID]; ok && !existing.CreatedAt.IsZero() {
		rec.CreatedAt = existing.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	m.queues[rec.ID] = rec
	return nil
}

func (m *MemoryStore) GetQueue(_ context.Context, workspace, name string) (*QueueRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.queues[QueueID(workspace, name)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	return &cp, nil
}

func (m *MemoryStore) ListQueues(_ context.Context, workspace string) ([]QueueRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]QueueRecord, 0)
	for id := range m.queues {
		rec := m.queues[id]
		if workspace != "" && rec.Workspace != workspace {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Workspace != out[j].Workspace {
			return out[i].Workspace < out[j].Workspace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *MemoryStore) DeleteQueue(_ context.Context, workspace, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.queues, QueueID(workspace, name))
	return nil
}

// ---- Workloads --------------------------------------------------------------

func (m *MemoryStore) UpsertWorkload(_ context.Context, wl *WorkloadRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec := *wl
	if rec.ID == "" {
		rec.ID = WorkloadID(rec.Workspace, rec.Cluster, rec.Kind, rec.Name)
	}
	if existing, ok := m.workloads[rec.ID]; ok && !existing.CreatedAt.IsZero() {
		rec.CreatedAt = existing.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	if rec.SyncState == "" {
		rec.SyncState = SyncPending
	}
	if rec.DesiredGeneration == 0 {
		rec.DesiredGeneration = 1
	}
	rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
	m.workloads[rec.ID] = rec
	return nil
}

func (m *MemoryStore) GetWorkload(_ context.Context, id string) (*WorkloadRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.workloads[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	cp.ExternalLabels = cloneLabels(rec.ExternalLabels)
	return &cp, nil
}

func (m *MemoryStore) ListWorkloads(_ context.Context, f *WorkloadFilter) (WorkloadPage, error) {
	if f == nil {
		f = &WorkloadFilter{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	matched := make([]WorkloadRecord, 0, len(m.workloads))
	for id := range m.workloads {
		rec := m.workloads[id]
		if f.TenantID != "" && rec.TenantID != f.TenantID {
			continue
		}
		if f.Workspace != "" && rec.Workspace != f.Workspace {
			continue
		}
		if f.Cluster != "" && rec.Cluster != f.Cluster {
			continue
		}
		if f.Kind != "" && rec.Kind != f.Kind {
			continue
		}
		if f.Phase != "" && rec.ObservedPhase != f.Phase {
			continue
		}
		rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
		matched = append(matched, rec)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].ID < matched[j].ID
	})
	total := len(matched)
	offset := decodeOffset(f.PageToken)
	if offset > total {
		offset = total
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 500 {
		pageSize = 500
	}
	end := offset + pageSize
	if end > total {
		end = total
	}
	slice := matched[offset:end]
	items := make([]WorkloadRecord, len(slice))
	copy(items, slice)
	page := WorkloadPage{
		Items:     items,
		TotalSize: total,
	}
	if end < total {
		page.NextPageToken = encodeOffset(end)
	}
	return page, nil
}

func (m *MemoryStore) DeleteWorkload(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.workloads, id)
	return nil
}

func (m *MemoryStore) ListPendingSync(_ context.Context, limit int) ([]WorkloadRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkloadRecord, 0)
	for id := range m.workloads {
		rec := m.workloads[id]
		if rec.Deleting || rec.SyncState == SyncPending || rec.SyncState == SyncError || rec.SyncedGeneration < rec.DesiredGeneration {
			if rec.SyncState == SyncArchived && !rec.Deleting {
				continue
			}
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.Before(out[j].UpdatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) ListTerminalBefore(_ context.Context, cutoff time.Time, limit int) ([]WorkloadRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkloadRecord, 0)
	for id := range m.workloads {
		rec := m.workloads[id]
		if rec.SyncState != SyncSynced || rec.TerminalAt == nil || rec.Deleting {
			continue
		}
		if !rec.TerminalAt.After(cutoff) {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TerminalAt.Before(*out[j].TerminalAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---- Metering ---------------------------------------------------------------

func (m *MemoryStore) UpsertMeteringRecord(_ context.Context, rec *MeteringRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	cp.ExternalLabels = cloneLabels(cp.ExternalLabels)
	m.metering[cp.ID] = cp
	return nil
}

func (m *MemoryStore) QueryMetering(_ context.Context, workspace string, from, to *time.Time) ([]MeteringRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]MeteringRecord, 0)
	for id := range m.metering {
		rec := m.metering[id]
		if workspace != "" && rec.Workspace != workspace {
			continue
		}
		if to != nil && rec.WindowStart.After(*to) {
			continue
		}
		if from != nil && rec.WindowEnd.Before(*from) {
			continue
		}
		rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WindowStart.Before(out[j].WindowStart) })
	return out, nil
}

func (m *MemoryStore) ListMeteringRecords(_ context.Context, f *MeteringFilter) (MeteringPage, error) {
	if f == nil {
		f = &MeteringFilter{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	matched := make([]MeteringRecord, 0, len(m.metering))
	for id := range m.metering {
		rec := m.metering[id]
		if f.TenantID != "" && rec.TenantID != f.TenantID {
			continue
		}
		if f.Workspace != "" && rec.Workspace != f.Workspace {
			continue
		}
		if f.Cluster != "" && rec.Cluster != f.Cluster {
			continue
		}
		if f.Metric != "" && rec.Metric != f.Metric {
			continue
		}
		if f.To != nil && rec.WindowStart.After(*f.To) {
			continue
		}
		if f.From != nil && rec.WindowEnd.Before(*f.From) {
			continue
		}
		rec.ExternalLabels = cloneLabels(rec.ExternalLabels)
		matched = append(matched, rec)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.Before(matched[j].CreatedAt)
		}
		return matched[i].ID < matched[j].ID
	})
	total := len(matched)
	offset := decodeOffset(f.PageToken)
	if offset > total {
		offset = total
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > 1000 {
		pageSize = 1000
	}
	end := offset + pageSize
	if end > total {
		end = total
	}
	items := make([]MeteringRecord, end-offset)
	copy(items, matched[offset:end])
	page := MeteringPage{
		Items:     items,
		TotalSize: total,
	}
	if end < total {
		page.NextPageToken = encodeOffset(end)
	}
	return page, nil
}

// ---- Idempotency ------------------------------------------------------------

func (m *MemoryStore) GetIdempotency(_ context.Context, scope, key string, now time.Time) (*IdempotencyRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.idempotency[scope+"|"+key]
	if !ok || !rec.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	cp := rec
	cp.ResponseBody = append([]byte(nil), rec.ResponseBody...)
	return &cp, nil
}

func (m *MemoryStore) SaveIdempotency(_ context.Context, rec *IdempotencyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for k, existing := range m.idempotency {
		if !existing.ExpiresAt.After(now) {
			delete(m.idempotency, k)
		}
	}
	cp := *rec
	cp.ResponseBody = append([]byte(nil), rec.ResponseBody...)
	m.idempotency[cp.Scope+"|"+cp.Key] = cp
	return nil
}

func (m *MemoryStore) Close() error { return nil }
