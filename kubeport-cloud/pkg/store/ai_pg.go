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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

func (p *PGStore) UpsertAIModel(ctx context.Context, m AIModelRecord) (*AIModelRecord, error) {
	prev, err := p.GetAIModel(ctx, m.Name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	norm := normalizeAIModel(m, prev, time.Now().UTC())
	backendsJSON, _ := json.Marshal(norm.Backends)
	const q = `
INSERT INTO ai_models (
  name, display_name, owner_workspace, billing_mode, routing_strategy, backends_json,
  input_price_per_1m, cached_input_price_per_1m, output_price_per_1m, reasoning_price_per_1m,
  currency, max_context_tokens, enabled, updated_at
) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::numeric,$8::numeric,$9::numeric,$10::numeric,$11,$12,$13,NOW())
ON CONFLICT (name) DO UPDATE SET
  display_name = EXCLUDED.display_name,
  owner_workspace = EXCLUDED.owner_workspace,
  billing_mode = EXCLUDED.billing_mode,
  routing_strategy = EXCLUDED.routing_strategy,
  backends_json = EXCLUDED.backends_json,
  input_price_per_1m = EXCLUDED.input_price_per_1m,
  cached_input_price_per_1m = EXCLUDED.cached_input_price_per_1m,
  output_price_per_1m = EXCLUDED.output_price_per_1m,
  reasoning_price_per_1m = EXCLUDED.reasoning_price_per_1m,
  currency = EXCLUDED.currency,
  max_context_tokens = EXCLUDED.max_context_tokens,
  enabled = EXCLUDED.enabled,
  updated_at = NOW()
RETURNING name, display_name, owner_workspace, billing_mode, routing_strategy, backends_json,
  input_price_per_1m::text, cached_input_price_per_1m::text, output_price_per_1m::text, reasoning_price_per_1m::text,
  currency, max_context_tokens, enabled, created_at, updated_at`
	var out AIModelRecord
	var rawBackends []byte
	err = p.pool.QueryRow(ctx, q,
		norm.Name, norm.DisplayName, norm.OwnerWorkspace, norm.BillingMode, norm.RoutingStrategy, string(backendsJSON),
		zeroIfEmpty(norm.InputPricePer1M), zeroIfEmpty(norm.CachedInputPricePer1M),
		zeroIfEmpty(norm.OutputPricePer1M), zeroIfEmpty(norm.ReasoningPricePer1M),
		norm.Currency, norm.MaxContextTokens, norm.Enabled,
	).Scan(
		&out.Name, &out.DisplayName, &out.OwnerWorkspace, &out.BillingMode, &out.RoutingStrategy, &rawBackends,
		&out.InputPricePer1M, &out.CachedInputPricePer1M, &out.OutputPricePer1M, &out.ReasoningPricePer1M,
		&out.Currency, &out.MaxContextTokens, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawBackends, &out.Backends)
	for i := range out.Backends {
		out.Backends[i].HasAPIKey = strings.TrimSpace(out.Backends[i].APIKey) != ""
	}
	return &out, nil
}

func zeroIfEmpty(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "0"
	}
	return s
}

func (p *PGStore) GetAIModel(ctx context.Context, name string) (*AIModelRecord, error) {
	const q = `SELECT name, display_name, owner_workspace, billing_mode, routing_strategy, backends_json,
  input_price_per_1m::text, cached_input_price_per_1m::text, output_price_per_1m::text, reasoning_price_per_1m::text,
  currency, max_context_tokens, enabled, created_at, updated_at
  FROM ai_models WHERE name = $1`
	var out AIModelRecord
	var rawBackends []byte
	err := p.pool.QueryRow(ctx, q, name).Scan(
		&out.Name, &out.DisplayName, &out.OwnerWorkspace, &out.BillingMode, &out.RoutingStrategy, &rawBackends,
		&out.InputPricePer1M, &out.CachedInputPricePer1M, &out.OutputPricePer1M, &out.ReasoningPricePer1M,
		&out.Currency, &out.MaxContextTokens, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawBackends, &out.Backends)
	for i := range out.Backends {
		out.Backends[i].HasAPIKey = strings.TrimSpace(out.Backends[i].APIKey) != ""
	}
	return &out, nil
}

func (p *PGStore) ListAIModels(ctx context.Context, ownerWorkspace string, enabledOnly bool) ([]AIModelRecord, error) {
	const q = `SELECT name, display_name, owner_workspace, billing_mode, routing_strategy, backends_json,
  input_price_per_1m::text, cached_input_price_per_1m::text, output_price_per_1m::text, reasoning_price_per_1m::text,
  currency, max_context_tokens, enabled, created_at, updated_at
  FROM ai_models
  WHERE ($1 = '' OR owner_workspace = '' OR owner_workspace = $1)
    AND ($2 = FALSE OR enabled = TRUE)
  ORDER BY name`
	rows, err := p.pool.Query(ctx, q, ownerWorkspace, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIModelRecord
	for rows.Next() {
		var m AIModelRecord
		var rawBackends []byte
		if err := rows.Scan(
			&m.Name, &m.DisplayName, &m.OwnerWorkspace, &m.BillingMode, &m.RoutingStrategy, &rawBackends,
			&m.InputPricePer1M, &m.CachedInputPricePer1M, &m.OutputPricePer1M, &m.ReasoningPricePer1M,
			&m.Currency, &m.MaxContextTokens, &m.Enabled, &m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawBackends, &m.Backends)
		for i := range m.Backends {
			m.Backends[i].HasAPIKey = strings.TrimSpace(m.Backends[i].APIKey) != ""
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *PGStore) DeleteAIModel(ctx context.Context, name string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM ai_models WHERE name = $1`, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGStore) CreateAIAPIKey(ctx context.Context, k AIAPIKeyRecord) error {
	modelsJSON, _ := json.Marshal(k.AllowedModels)
	_, err := p.pool.Exec(ctx, `INSERT INTO ai_api_keys (
  key_id, name, prefix, token_hash, workspace, wallet_owner, created_by,
  allowed_models_json, rpm_limit, tpm_limit, monthly_budget, expires_at, revoked
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,NULLIF($11,'')::numeric,$12,$13)`,
		k.KeyID, k.Name, k.Prefix, k.TokenHash, k.Workspace, k.WalletOwner, k.CreatedBy,
		string(modelsJSON), k.RPMLimit, k.TPMLimit, strings.TrimSpace(k.MonthlyBudget), k.ExpiresAt, k.Revoked)
	return err
}

func (p *PGStore) LookupAIAPIKeyByHash(ctx context.Context, tokenHash string) (*AIAPIKeyRecord, error) {
	return p.scanAIKey(p.pool.QueryRow(ctx, `SELECT key_id, name, prefix, token_hash, workspace, wallet_owner, created_by,
  allowed_models_json, rpm_limit, tpm_limit, COALESCE(monthly_budget::text,''), expires_at, revoked, created_at, updated_at
  FROM ai_api_keys WHERE token_hash = $1`, tokenHash))
}

func (p *PGStore) GetAIAPIKey(ctx context.Context, workspace, keyID string) (*AIAPIKeyRecord, error) {
	return p.scanAIKey(p.pool.QueryRow(ctx, `SELECT key_id, name, prefix, token_hash, workspace, wallet_owner, created_by,
  allowed_models_json, rpm_limit, tpm_limit, COALESCE(monthly_budget::text,''), expires_at, revoked, created_at, updated_at
  FROM ai_api_keys WHERE key_id = $1 AND ($2 = '' OR workspace = $2)`, keyID, workspace))
}

func (p *PGStore) scanAIKey(row pgx.Row) (*AIAPIKeyRecord, error) {
	var k AIAPIKeyRecord
	var rawModels []byte
	err := row.Scan(
		&k.KeyID, &k.Name, &k.Prefix, &k.TokenHash, &k.Workspace, &k.WalletOwner, &k.CreatedBy,
		&rawModels, &k.RPMLimit, &k.TPMLimit, &k.MonthlyBudget, &k.ExpiresAt, &k.Revoked, &k.CreatedAt, &k.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawModels, &k.AllowedModels)
	return &k, nil
}

func (p *PGStore) ListAIAPIKeys(ctx context.Context, workspace string) ([]AIAPIKeyRecord, error) {
	rows, err := p.pool.Query(ctx, `SELECT key_id, name, prefix, token_hash, workspace, wallet_owner, created_by,
  allowed_models_json, rpm_limit, tpm_limit, COALESCE(monthly_budget::text,''), expires_at, revoked, created_at, updated_at
  FROM ai_api_keys WHERE ($1 = '' OR workspace = $1) ORDER BY created_at DESC, key_id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIAPIKeyRecord
	for rows.Next() {
		var k AIAPIKeyRecord
		var rawModels []byte
		if err := rows.Scan(
			&k.KeyID, &k.Name, &k.Prefix, &k.TokenHash, &k.Workspace, &k.WalletOwner, &k.CreatedBy,
			&rawModels, &k.RPMLimit, &k.TPMLimit, &k.MonthlyBudget, &k.ExpiresAt, &k.Revoked, &k.CreatedAt, &k.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawModels, &k.AllowedModels)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (p *PGStore) RevokeAIAPIKey(ctx context.Context, workspace, keyID string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE ai_api_keys SET revoked = TRUE, updated_at = NOW() WHERE key_id = $1 AND ($2 = '' OR workspace = $2)`, keyID, workspace)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGStore) RecordAITokenUsageBatch(ctx context.Context, recs []AITokenUsageRecord) (int, error) {
	if len(recs) == 0 {
		return 0, nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted := 0
	for _, r := range recs {
		if strings.TrimSpace(r.RequestID) == "" {
			continue
		}
		cost := zeroIfEmpty(r.CostAmount)
		cur := r.Currency
		if cur == "" {
			cur = "CNY"
		}
		bm := r.BillingMode
		if bm == "" {
			bm = AIBillingModeToken
		}
		ts := r.CreatedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		tag, err := tx.Exec(ctx, `INSERT INTO ai_token_usage (
  request_id, workspace, wallet_owner, key_id, model, backend_id, cluster, billing_mode,
  endpoint, stream, prompt_tokens, cached_input_tokens, completion_tokens, reasoning_tokens, total_tokens,
  estimated, cost_amount, currency, status_code, latency_ms, ttft_ms, settlement_batch_id, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::numeric,$18,$19,$20,$21,$22,$23)
ON CONFLICT (request_id) DO NOTHING`,
			r.RequestID, r.Workspace, r.WalletOwner, r.KeyID, r.Model, r.BackendID, r.Cluster, bm,
			r.Endpoint, r.Stream, r.PromptTokens, r.CachedInputTokens, r.CompletionTokens, r.ReasoningTokens, r.TotalTokens,
			r.Estimated, cost, cur, r.StatusCode, r.LatencyMS, r.TTFTMS, r.SettlementBatchID, ts,
		)
		if err != nil {
			return 0, err
		}
		inserted += int(tag.RowsAffected())
	}
	return inserted, tx.Commit(ctx)
}

func (p *PGStore) ListAITokenUsage(ctx context.Context, filter AITokenUsageFilter) ([]AITokenUsageRecord, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT request_id, workspace, wallet_owner, key_id, model, backend_id, cluster, billing_mode,
  endpoint, stream, prompt_tokens, cached_input_tokens, completion_tokens, reasoning_tokens, total_tokens,
  estimated, cost_amount::text, currency, status_code, latency_ms, ttft_ms, settlement_batch_id, created_at
  FROM ai_token_usage
  WHERE ($1 = '' OR workspace = $1)
    AND ($2 = '' OR wallet_owner = $2)
    AND ($3 = '' OR key_id = $3)
    AND ($4 = '' OR model = $4)
    AND ($5::timestamptz IS NULL OR created_at >= $5)
    AND ($6::timestamptz IS NULL OR created_at < $6)
  ORDER BY created_at DESC, request_id
  LIMIT $7`,
		filter.Workspace, filter.WalletOwner, filter.KeyID, filter.Model, filter.From, filter.To, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AITokenUsageRecord
	for rows.Next() {
		var r AITokenUsageRecord
		if err := rows.Scan(
			&r.RequestID, &r.Workspace, &r.WalletOwner, &r.KeyID, &r.Model, &r.BackendID, &r.Cluster, &r.BillingMode,
			&r.Endpoint, &r.Stream, &r.PromptTokens, &r.CachedInputTokens, &r.CompletionTokens, &r.ReasoningTokens, &r.TotalTokens,
			&r.Estimated, &r.CostAmount, &r.Currency, &r.StatusCode, &r.LatencyMS, &r.TTFTMS, &r.SettlementBatchID, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGStore) SumAIKeySpendSince(ctx context.Context, keyID string, since time.Time) (string, error) {
	rows, err := p.pool.Query(ctx, `SELECT cost_amount::text FROM ai_token_usage WHERE key_id = $1 AND ($2::timestamptz IS NULL OR created_at >= $2)`,
		keyID, nullTimeIfZero(since))
	if err != nil {
		return "0.000000", err
	}
	defer rows.Close()
	var vals []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return "0.000000", err
		}
		vals = append(vals, c)
	}
	if err := rows.Err(); err != nil {
		return "0.000000", err
	}
	sum, err := pricing.SumDecimals6(vals)
	if err != nil {
		return "0.000000", err
	}
	return pricing.FormatRat6(sum), nil
}

func nullTimeIfZero(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (p *PGStore) SettlePendingTokenUsage(ctx context.Context, force bool, now time.Time) ([]AITokenSettlement, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	gRows, err := p.pool.Query(ctx, `SELECT DISTINCT workspace, wallet_owner, currency FROM ai_token_usage WHERE settlement_batch_id = '' ORDER BY workspace, wallet_owner, currency`)
	if err != nil {
		return nil, err
	}
	var groups []settlementGroupKey
	for gRows.Next() {
		var g settlementGroupKey
		if err := gRows.Scan(&g.Workspace, &g.WalletOwner, &g.Currency); err != nil {
			gRows.Close()
			return nil, err
		}
		groups = append(groups, g)
	}
	gRows.Close()
	if err := gRows.Err(); err != nil {
		return nil, err
	}

	var out []AITokenSettlement
	for idx, g := range groups {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return out, err
		}
		st, settled, sErr := p.settleOneGroupPG(ctx, tx, g, idx, force, now)
		if sErr != nil {
			_ = tx.Rollback(ctx)
			return out, sErr
		}
		if err := tx.Commit(ctx); err != nil {
			return out, err
		}
		if settled {
			out = append(out, st)
		}
	}
	return out, nil
}

func (p *PGStore) settleOneGroupPG(ctx context.Context, tx pgx.Tx, g settlementGroupKey, idx int, force bool, now time.Time) (AITokenSettlement, bool, error) {
	rows, err := tx.Query(ctx, `SELECT request_id, prompt_tokens, cached_input_tokens, completion_tokens, reasoning_tokens, total_tokens, cost_amount::text
  FROM ai_token_usage
  WHERE settlement_batch_id = '' AND workspace = $1 AND wallet_owner = $2 AND currency = $3
  FOR UPDATE SKIP LOCKED`, g.Workspace, g.WalletOwner, g.Currency)
	if err != nil {
		return AITokenSettlement{}, false, err
	}
	var (
		reqIDs                                            []string
		costs                                             []string
		promptTot, cachedTot, completionTot, reasoningTot int64
		totalTokens                                       int64
	)
	for rows.Next() {
		var id, cost string
		var pt, ct, cp, rt, tt int64
		if err := rows.Scan(&id, &pt, &ct, &cp, &rt, &tt, &cost); err != nil {
			rows.Close()
			return AITokenSettlement{}, false, err
		}
		reqIDs = append(reqIDs, id)
		costs = append(costs, cost)
		promptTot += pt
		cachedTot += ct
		completionTot += cp
		reasoningTot += rt
		totalTokens += tt
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(reqIDs) == 0 {
		return AITokenSettlement{}, false, err
	}

	sumRat, err := pricing.SumDecimals6(costs)
	if err != nil {
		return AITokenSettlement{}, false, err
	}

	var batchID, debitAmt, walletTxID string
	if sumRat.Sign() == 0 {
		batchID = fmt.Sprintf("free-ai-%d-%d", now.UnixNano(), idx)
		debitAmt = "0.00"
	} else {
		debitAmt = wallet.Format(sumRat)
		pos, _ := wallet.Positive(debitAmt)
		if !pos && !force {
			return AITokenSettlement{}, false, nil
		}
		batchID = fmt.Sprintf("ai-batch-%d-%d", now.UnixNano(), idx)
		if pos {
			_, wtx, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
				Workspace:      g.Workspace,
				Owner:          g.WalletOwner,
				Currency:       g.Currency,
				Type:           wallet.Debit,
				Amount:         debitAmt,
				EntryID:        "ai-tokens:" + batchID,
				Reason:         fmt.Sprintf("AI Gateway tokens (%d requests, %d tokens)", len(reqIDs), totalTokens),
				Operator:       "system:aigateway",
				AllowOverdraft: true,
			})
			if err != nil {
				return AITokenSettlement{}, false, err
			}
			walletTxID = wtx.ID
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE ai_token_usage SET settlement_batch_id = $1 WHERE request_id = ANY($2)`, batchID, reqIDs); err != nil {
		return AITokenSettlement{}, false, err
	}
	st := AITokenSettlement{
		BatchID:           batchID,
		Workspace:         g.Workspace,
		WalletOwner:       g.WalletOwner,
		Currency:          g.Currency,
		RequestCount:      len(reqIDs),
		PromptTokens:      promptTot,
		CachedInputTokens: cachedTot,
		CompletionTokens:  completionTot,
		ReasoningTokens:   reasoningTot,
		TotalTokens:       totalTokens,
		Amount:            debitAmt,
		WalletTxID:        walletTxID,
		SettledAt:         now,
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ai_token_settlements (
  batch_id, workspace, wallet_owner, currency, request_count,
  prompt_tokens, cached_input_tokens, completion_tokens, reasoning_tokens, total_tokens,
  amount, wallet_tx_id, settled_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::numeric,$12,$13)`,
		st.BatchID, st.Workspace, st.WalletOwner, st.Currency, st.RequestCount,
		st.PromptTokens, st.CachedInputTokens, st.CompletionTokens, st.ReasoningTokens, st.TotalTokens,
		st.Amount, st.WalletTxID, st.SettledAt,
	); err != nil {
		return AITokenSettlement{}, false, err
	}
	return st, true, nil
}

func (p *PGStore) ListAITokenSettlements(ctx context.Context, workspace string, limit int) ([]AITokenSettlement, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT batch_id, workspace, wallet_owner, currency, request_count,
  prompt_tokens, cached_input_tokens, completion_tokens, reasoning_tokens, total_tokens,
  amount::text, wallet_tx_id, settled_at
  FROM ai_token_settlements WHERE ($1 = '' OR workspace = $1) ORDER BY settled_at DESC, batch_id DESC LIMIT $2`,
		workspace, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AITokenSettlement
	for rows.Next() {
		var s AITokenSettlement
		if err := rows.Scan(
			&s.BatchID, &s.Workspace, &s.WalletOwner, &s.Currency, &s.RequestCount,
			&s.PromptTokens, &s.CachedInputTokens, &s.CompletionTokens, &s.ReasoningTokens, &s.TotalTokens,
			&s.Amount, &s.WalletTxID, &s.SettledAt,
		); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
