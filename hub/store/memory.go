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
	"sync"
	"time"
)

// MemoryStore is an in-process Store implementation used when --database-url
// is unset (local development, single-cluster smoke runs, and unit tests).
type MemoryStore struct {
	mu          sync.RWMutex
	workspaces  map[string]WorkspaceRecord
	workloads   map[string]WorkloadRecord
	metering    map[string]MeteringRecord
	idempotency map[string]IdempotencyRecord
}

// NewMemory creates an empty in-memory Store.
func NewMemory() *MemoryStore {
	return &MemoryStore{
		workspaces:  map[string]WorkspaceRecord{},
		workloads:   map[string]WorkloadRecord{},
		metering:    map[string]MeteringRecord{},
		idempotency: map[string]IdempotencyRecord{},
	}
}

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
	return &cp, nil
}

func (m *MemoryStore) ListWorkspaces(_ context.Context) ([]WorkspaceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceRecord, 0, len(m.workspaces))
	for _, rec := range m.workspaces {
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

func (m *MemoryStore) UpsertMeteringRecord(_ context.Context, rec *MeteringRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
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
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WindowStart.Before(out[j].WindowStart) })
	return out, nil
}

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
