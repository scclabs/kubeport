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
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

func cloneAIModel(m AIModelRecord) AIModelRecord {
	if len(m.Backends) > 0 {
		m.Backends = slices.Clone(m.Backends)
	}
	return m
}

func cloneAIKey(k AIAPIKeyRecord) AIAPIKeyRecord {
	k.AllowedModels = slices.Clone(k.AllowedModels)
	if k.ExpiresAt != nil {
		t := *k.ExpiresAt
		k.ExpiresAt = &t
	}
	return k
}

func normalizeAIModel(m AIModelRecord, prev *AIModelRecord, now time.Time) AIModelRecord {
	if m.BillingMode == "" {
		m.BillingMode = AIBillingModeToken
	}
	if m.RoutingStrategy == "" {
		m.RoutingStrategy = AIRoutingWeighted
	}
	if m.Currency == "" {
		m.Currency = "CNY"
	} else {
		m.Currency = strings.ToUpper(strings.TrimSpace(m.Currency))
	}
	prevKeys := map[string]string{}
	if prev != nil {
		m.CreatedAt = prev.CreatedAt
		for _, pb := range prev.Backends {
			if pb.APIKey != "" {
				prevKeys[pb.ID] = pb.APIKey
			}
		}
	} else if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	m.UpdatedAt = now

	backends := make([]AIModelBackend, len(m.Backends))
	for i, b := range m.Backends {
		if strings.TrimSpace(b.ID) == "" {
			b.ID = fmt.Sprintf("backend-%d", i+1)
		}
		if b.Weight <= 0 {
			b.Weight = 100
		}
		if strings.TrimSpace(b.APIKey) == "" {
			if oldKey, ok := prevKeys[b.ID]; ok && oldKey != "" {
				b.APIKey = oldKey
			}
		}
		b.HasAPIKey = strings.TrimSpace(b.APIKey) != ""
		backends[i] = b
	}
	m.Backends = backends
	return m
}

func (m *MemoryStore) UpsertAIModel(_ context.Context, mod AIModelRecord) (*AIModelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	var prevPtr *AIModelRecord
	if prev, ok := m.aiModels[mod.Name]; ok {
		prevPtr = &prev
	}
	normalized := normalizeAIModel(cloneAIModel(mod), prevPtr, now)
	m.aiModels[normalized.Name] = cloneAIModel(normalized)
	cp := cloneAIModel(normalized)
	return &cp, nil
}

func (m *MemoryStore) GetAIModel(_ context.Context, name string) (*AIModelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.aiModels[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneAIModel(mod)
	return &cp, nil
}

func (m *MemoryStore) ListAIModels(_ context.Context, ownerWorkspace string, enabledOnly bool) ([]AIModelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AIModelRecord
	for _, mod := range m.aiModels {
		if enabledOnly && !mod.Enabled {
			continue
		}
		if ownerWorkspace != "" && mod.OwnerWorkspace != "" && mod.OwnerWorkspace != ownerWorkspace {
			continue
		}
		out = append(out, cloneAIModel(mod))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) DeleteAIModel(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.aiModels[name]; !ok {
		return ErrNotFound
	}
	delete(m.aiModels, name)
	return nil
}

func (m *MemoryStore) CreateAIAPIKey(_ context.Context, k AIAPIKeyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if k.CreatedAt.IsZero() {
		k.CreatedAt = now
	}
	if k.UpdatedAt.IsZero() {
		k.UpdatedAt = now
	}
	cp := cloneAIKey(k)
	m.aiKeys[cp.TokenHash] = cp
	m.aiKeysByID[cp.KeyID] = cp.TokenHash
	return nil
}

func (m *MemoryStore) LookupAIAPIKeyByHash(_ context.Context, tokenHash string) (*AIAPIKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.aiKeys[tokenHash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneAIKey(k)
	return &cp, nil
}

func (m *MemoryStore) GetAIAPIKey(_ context.Context, workspace, keyID string) (*AIAPIKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	th, ok := m.aiKeysByID[keyID]
	if !ok {
		return nil, ErrNotFound
	}
	k := m.aiKeys[th]
	if workspace != "" && k.Workspace != workspace {
		return nil, ErrNotFound
	}
	cp := cloneAIKey(k)
	return &cp, nil
}

func (m *MemoryStore) ListAIAPIKeys(_ context.Context, workspace string) ([]AIAPIKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AIAPIKeyRecord
	for _, k := range m.aiKeys {
		if workspace != "" && k.Workspace != workspace {
			continue
		}
		out = append(out, cloneAIKey(k))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].KeyID < out[j].KeyID
	})
	return out, nil
}

func (m *MemoryStore) RevokeAIAPIKey(_ context.Context, workspace, keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	th, ok := m.aiKeysByID[keyID]
	if !ok {
		return ErrNotFound
	}
	k := m.aiKeys[th]
	if workspace != "" && k.Workspace != workspace {
		return ErrNotFound
	}
	k.Revoked = true
	k.UpdatedAt = time.Now().UTC()
	m.aiKeys[th] = k
	return nil
}

func (m *MemoryStore) RecordAITokenUsageBatch(_ context.Context, recs []AITokenUsageRecord) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	inserted := 0
	for _, rec := range recs {
		if strings.TrimSpace(rec.RequestID) == "" {
			continue
		}
		if _, exists := m.aiUsage[rec.RequestID]; exists {
			continue
		}
		if strings.TrimSpace(rec.CostAmount) == "" {
			rec.CostAmount = "0.000000"
		}
		if strings.TrimSpace(rec.Currency) == "" {
			rec.Currency = "CNY"
		}
		if strings.TrimSpace(rec.BillingMode) == "" {
			rec.BillingMode = AIBillingModeToken
		}
		if rec.CreatedAt.IsZero() {
			rec.CreatedAt = now
		}
		m.aiUsage[rec.RequestID] = rec
		inserted++
	}
	return inserted, nil
}

func (m *MemoryStore) ListAITokenUsage(_ context.Context, filter AITokenUsageFilter) ([]AITokenUsageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AITokenUsageRecord
	for _, r := range m.aiUsage {
		if filter.Workspace != "" && r.Workspace != filter.Workspace {
			continue
		}
		if filter.WalletOwner != "" && r.WalletOwner != filter.WalletOwner {
			continue
		}
		if filter.KeyID != "" && r.KeyID != filter.KeyID {
			continue
		}
		if filter.Model != "" && r.Model != filter.Model {
			continue
		}
		if filter.From != nil && r.CreatedAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && !r.CreatedAt.Before(*filter.To) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].RequestID < out[j].RequestID
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (m *MemoryStore) SumAIKeySpendSince(_ context.Context, keyID string, since time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := new(big.Rat)
	for _, r := range m.aiUsage {
		if r.KeyID != keyID {
			continue
		}
		if !since.IsZero() && r.CreatedAt.Before(since) {
			continue
		}
		if c := strings.TrimSpace(r.CostAmount); c != "" {
			if rat, err := wallet.Parse(c); err == nil {
				sum.Add(sum, rat)
			}
		}
	}
	return pricing.FormatRat6(sum), nil
}

type settlementGroupKey struct {
	Workspace   string
	WalletOwner string
	Currency    string
}

func (m *MemoryStore) SettlePendingTokenUsage(_ context.Context, force bool, now time.Time) ([]AITokenSettlement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	grouped := map[settlementGroupKey][]AITokenUsageRecord{}
	for _, r := range m.aiUsage {
		if r.SettlementBatchID != "" {
			continue
		}
		cur := r.Currency
		if cur == "" {
			cur = "CNY"
		}
		k := settlementGroupKey{Workspace: r.Workspace, WalletOwner: r.WalletOwner, Currency: cur}
		grouped[k] = append(grouped[k], r)
	}

	keys := make([]settlementGroupKey, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Workspace != keys[j].Workspace {
			return keys[i].Workspace < keys[j].Workspace
		}
		if keys[i].WalletOwner != keys[j].WalletOwner {
			return keys[i].WalletOwner < keys[j].WalletOwner
		}
		return keys[i].Currency < keys[j].Currency
	})

	var settlements []AITokenSettlement
	for _, k := range keys {
		recs := grouped[k]
		var (
			costs                                             []string
			promptTot, cachedTot, completionTot, reasoningTot int64
			totalTokens                                       int64
		)
		for _, r := range recs {
			costs = append(costs, r.CostAmount)
			promptTot += r.PromptTokens
			cachedTot += r.CachedInputTokens
			completionTot += r.CompletionTokens
			reasoningTot += r.ReasoningTokens
			totalTokens += r.TotalTokens
		}
		sumRat, err := pricing.SumDecimals6(costs)
		if err != nil {
			return nil, err
		}

		var batchID string
		var debitAmt, walletTxID string
		if sumRat.Sign() == 0 {
			batchID = "free-" + m.genID("ai")
			debitAmt = "0.00"
		} else {
			debitAmt = wallet.Format(sumRat)
			pos, _ := wallet.Positive(debitAmt)
			if !pos && !force {
				// Let sub-cent micro-costs accumulate to >= 0.01 before creating a batch.
				continue
			}
			batchID = m.genID("ai-batch")
			if pos {
				_, tx, _, err := m.applyWalletLocked(ApplyWalletInput{
					Workspace:      k.Workspace,
					Owner:          k.WalletOwner,
					Currency:       k.Currency,
					Type:           wallet.Debit,
					Amount:         debitAmt,
					EntryID:        "ai-tokens:" + batchID,
					Reason:         fmt.Sprintf("AI Gateway tokens (%d requests, %d tokens)", len(recs), totalTokens),
					Operator:       "system:aigateway",
					AllowOverdraft: true,
				})
				if err != nil {
					return nil, err
				}
				walletTxID = tx.ID
			}
		}

		for _, r := range recs {
			r.SettlementBatchID = batchID
			m.aiUsage[r.RequestID] = r
		}
		st := AITokenSettlement{
			BatchID:           batchID,
			Workspace:         k.Workspace,
			WalletOwner:       k.WalletOwner,
			Currency:          k.Currency,
			RequestCount:      len(recs),
			PromptTokens:      promptTot,
			CachedInputTokens: cachedTot,
			CompletionTokens:  completionTot,
			ReasoningTokens:   reasoningTot,
			TotalTokens:       totalTokens,
			Amount:            debitAmt,
			WalletTxID:        walletTxID,
			SettledAt:         now,
		}
		m.aiSettlements = append(m.aiSettlements, st)
		settlements = append(settlements, st)
	}
	return settlements, nil
}

func (m *MemoryStore) ListAITokenSettlements(_ context.Context, workspace string, limit int) ([]AITokenSettlement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AITokenSettlement
	for _, s := range m.aiSettlements {
		if workspace != "" && s.Workspace != workspace {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].SettledAt.Equal(out[j].SettledAt) {
			return out[i].SettledAt.After(out[j].SettledAt)
		}
		return out[i].BatchID > out[j].BatchID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
