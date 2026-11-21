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

// Package sync implements kp-hub's Level-Triggered Sync Engine.
//
// Desired workload intents live in hub/store (PostgreSQL or in-memory).
// Instead of an edge-triggered workflow engine, this reconciler continuously
// drives each pending or deleting workload toward its target spoke cluster
// and garbage-collects terminal spoke CRDs after a retention grace window
// while keeping the permanent history archived in hub/store.
package sync

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/store"
)

const (
	// DefaultInterval is the background level-triggered reconciliation cadence.
	DefaultInterval = 5 * time.Second
	// DefaultTerminalRetention is the grace window before terminal batch CRDs
	// are pruned from spoke etcd while remaining archived in the Hub store.
	DefaultTerminalRetention = 5 * time.Minute
)

// ObservedState is the status snapshot returned after reconciling a workload on its spoke.
type ObservedState struct {
	Phase      string
	StatusJSON json.RawMessage
}

// SpokeApplier reconciles one workload record against its target spoke cluster.
type SpokeApplier interface {
	ApplyWorkload(ctx context.Context, rec *store.WorkloadRecord) (*ObservedState, error)
	DeleteWorkload(ctx context.Context, rec *store.WorkloadRecord) error
}

// Engine reconciles desired workload state from Store to spoke clusters.
type Engine struct {
	store             store.Store
	applier           SpokeApplier
	log               *slog.Logger
	interval          time.Duration
	terminalRetention time.Duration
	now               func() time.Time
	wake              chan struct{}
}

// Options tunes Engine behavior.
type Options struct {
	Interval          time.Duration
	TerminalRetention time.Duration
	Log               *slog.Logger
}

// New constructs a Level-Triggered Sync Engine.
func New(st store.Store, applier SpokeApplier, opts Options) *Engine {
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.TerminalRetention <= 0 {
		opts.TerminalRetention = DefaultTerminalRetention
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Engine{
		store:             st,
		applier:           applier,
		log:               opts.Log,
		interval:          opts.Interval,
		terminalRetention: opts.TerminalRetention,
		now:               time.Now,
		wake:              make(chan struct{}, 1),
	}
}

// Trigger requests an immediate non-blocking reconciliation pass.
func (e *Engine) Trigger() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Run loops until ctx is cancelled, reconciling pending intents and pruning
// expired terminal spoke CRDs.
func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
			e.ReconcileOnce(ctx)
		case <-ticker.C:
			e.ReconcileOnce(ctx)
		}
	}
}

// ReconcileOnce runs one full level-triggered convergence pass and one terminal
// CRD cleanup pass.
func (e *Engine) ReconcileOnce(ctx context.Context) {
	if e.store == nil || e.applier == nil {
		return
	}
	e.syncPending(ctx)
	e.pruneTerminal(ctx)
}

func (e *Engine) syncPending(ctx context.Context) {
	items, err := e.store.ListPendingSync(ctx, 100)
	if err != nil {
		e.log.Error("sync: list pending workloads", "err", err)
		return
	}
	for i := range items {
		rec := items[i]
		if rec.Deleting {
			if err := e.applier.DeleteWorkload(ctx, &rec); err != nil {
				rec.SyncState = store.SyncError
				rec.LastError = err.Error()
				rec.UpdatedAt = e.now().UTC()
				if uerr := e.store.UpsertWorkload(ctx, &rec); uerr != nil {
					e.log.Error("sync: persist delete error state", "id", rec.ID, "err", uerr)
				}
				continue
			}
			if derr := e.store.DeleteWorkload(ctx, rec.ID); derr != nil {
				e.log.Error("sync: delete workload record", "id", rec.ID, "err", derr)
			}
			continue
		}

		obs, err := e.applier.ApplyWorkload(ctx, &rec)
		if err != nil {
			rec.SyncState = store.SyncError
			rec.LastError = err.Error()
			rec.UpdatedAt = e.now().UTC()
			if uerr := e.store.UpsertWorkload(ctx, &rec); uerr != nil {
				e.log.Error("sync: persist apply error state", "id", rec.ID, "err", uerr)
			}
			continue
		}

		now := e.now().UTC()
		rec.SyncState = store.SyncSynced
		rec.SyncedGeneration = rec.DesiredGeneration
		rec.LastError = ""
		rec.UpdatedAt = now
		if obs != nil {
			if obs.Phase != "" {
				rec.ObservedPhase = obs.Phase
			}
			if len(obs.StatusJSON) > 0 {
				rec.StatusJSON = obs.StatusJSON
			}
		}
		if isTerminalBatch(rec.Kind, rec.ObservedPhase) && rec.TerminalAt == nil {
			t := now
			rec.TerminalAt = &t
		}
		if uerr := e.store.UpsertWorkload(ctx, &rec); uerr != nil {
			e.log.Error("sync: persist synced workload", "id", rec.ID, "err", uerr)
		}
	}
}

func (e *Engine) pruneTerminal(ctx context.Context) {
	cutoff := e.now().UTC().Add(-e.terminalRetention)
	items, err := e.store.ListTerminalBefore(ctx, cutoff, 100)
	if err != nil {
		e.log.Error("sync: list terminal workloads", "err", err)
		return
	}
	for i := range items {
		rec := items[i]
		if !isTerminalBatch(rec.Kind, rec.ObservedPhase) {
			continue
		}
		if err := e.applier.DeleteWorkload(ctx, &rec); err != nil {
			e.log.Warn("sync: prune terminal spoke CRD failed", "id", rec.ID, "err", err)
			continue
		}
		// Keep the permanent record in Store for history & billing; mark Archived
		// so the Sync Engine never re-creates it on the spoke.
		rec.SyncState = store.SyncArchived
		rec.UpdatedAt = e.now().UTC()
		if uerr := e.store.UpsertWorkload(ctx, &rec); uerr != nil {
			e.log.Error("sync: persist archived workload", "id", rec.ID, "err", uerr)
		}
	}
}

func isTerminalBatch(kind, phase string) bool {
	if phase != wellknown.PhaseSucceeded && phase != wellknown.PhaseFailed {
		return false
	}
	switch kind {
	case "TrainJob", "ImageBuild", "RLJob":
		return true
	default:
		return false
	}
}
