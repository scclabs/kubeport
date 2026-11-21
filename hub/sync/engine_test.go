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

package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/store"
)

type fakeApplier struct {
	applyErr  error
	applyObs  *ObservedState
	applied   []string
	deleted   []string
	deleteErr error
}

func (f *fakeApplier) ApplyWorkload(_ context.Context, rec *store.WorkloadRecord) (*ObservedState, error) {
	f.applied = append(f.applied, rec.ID)
	if f.applyErr != nil {
		return nil, f.applyErr
	}
	return f.applyObs, nil
}

func (f *fakeApplier) DeleteWorkload(_ context.Context, rec *store.WorkloadRecord) error {
	f.deleted = append(f.deleted, rec.ID)
	return f.deleteErr
}

func TestEngineConvergenceRetryAndTerminalArchive(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	applier := &fakeApplier{applyErr: errors.New("spoke unreachable")}
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	eng := New(st, applier, Options{TerminalRetention: 5 * time.Minute})
	eng.now = func() time.Time { return now }

	id := store.WorkloadID("acme", "beijing", "TrainJob", "run-1")
	if err := st.UpsertWorkload(ctx, &store.WorkloadRecord{
		ID:        id,
		Workspace: "acme",
		Cluster:   "beijing",
		Kind:      "TrainJob",
		Name:      "run-1",
		SyncState: store.SyncPending,
	}); err != nil {
		t.Fatal(err)
	}

	// First pass fails -> stays retryable in SyncError.
	eng.ReconcileOnce(ctx)
	wl, _ := st.GetWorkload(ctx, id)
	if wl.SyncState != store.SyncError || wl.LastError == "" {
		t.Fatalf("expected SyncError after spoke failure, got %+v", wl)
	}

	// Spoke recovers and reports Succeeded -> SyncSynced with TerminalAt set.
	applier.applyErr = nil
	applier.applyObs = &ObservedState{Phase: wellknown.PhaseSucceeded}
	eng.ReconcileOnce(ctx)
	wl, _ = st.GetWorkload(ctx, id)
	if wl.SyncState != store.SyncSynced || wl.TerminalAt == nil || wl.ObservedPhase != wellknown.PhaseSucceeded {
		t.Fatalf("expected SyncSynced terminal workload, got %+v", wl)
	}

	// Before 5m grace window: spoke CRD must NOT be deleted.
	now = now.Add(4 * time.Minute)
	eng.ReconcileOnce(ctx)
	if len(applier.deleted) != 0 {
		t.Fatalf("pruned too early: %v", applier.deleted)
	}

	// After 5m grace window: spoke CRD is pruned, but Hub store archives permanently.
	now = now.Add(2 * time.Minute)
	eng.ReconcileOnce(ctx)
	if len(applier.deleted) != 1 || applier.deleted[0] != id {
		t.Fatalf("expected terminal spoke CRD deletion, got %v", applier.deleted)
	}
	wl, err := st.GetWorkload(ctx, id)
	if err != nil || wl.SyncState != store.SyncArchived {
		t.Fatalf("archived record must persist in Store with SyncArchived, got %+v err=%v", wl, err)
	}

	// Explicit user delete removes the record from Store too.
	wl.Deleting = true
	_ = st.UpsertWorkload(ctx, wl)
	eng.ReconcileOnce(ctx)
	if _, err := st.GetWorkload(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleting workload should be removed from Store, got err=%v", err)
	}
}
