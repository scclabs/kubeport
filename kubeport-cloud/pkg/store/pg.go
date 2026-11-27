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
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

// PGStore backs kubeport-cloud with PostgreSQL via pgxpool using strict ACID
// transactions for wallet balances, outbox events, and metering deductions.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore opens a pgxpool against databaseURL.
func NewPGStore(ctx context.Context, databaseURL string) (*PGStore, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &PGStore{pool: pool}, nil
}

func (p *PGStore) EnsureSchema(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, SchemaSQL)
	return err
}

func (p *PGStore) Close() {
	if p.pool != nil {
		p.pool.Close()
	}
}

func (p *PGStore) UpsertCluster(ctx context.Context, c ClusterRecord) (*ClusterRecord, error) {
	const q = `
INSERT INTO clusters (name, display_name, api_url, region, ca_pem, enabled, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, NOW())
ON CONFLICT (name) DO UPDATE SET
  display_name = EXCLUDED.display_name,
  api_url = EXCLUDED.api_url,
  region = EXCLUDED.region,
  ca_pem = EXCLUDED.ca_pem,
  enabled = EXCLUDED.enabled,
  updated_at = NOW()
RETURNING name, display_name, api_url, region, ca_pem, enabled, created_at, updated_at`
	var out ClusterRecord
	err := p.pool.QueryRow(ctx, q, c.Name, c.DisplayName, c.APIURL, c.Region, c.CAPEM, c.Enabled).
		Scan(&out.Name, &out.DisplayName, &out.APIURL, &out.Region, &out.CAPEM, &out.Enabled, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (p *PGStore) GetCluster(ctx context.Context, name string) (*ClusterRecord, error) {
	var out ClusterRecord
	err := p.pool.QueryRow(ctx, `SELECT name, display_name, api_url, region, ca_pem, enabled, created_at, updated_at FROM clusters WHERE name = $1`, name).
		Scan(&out.Name, &out.DisplayName, &out.APIURL, &out.Region, &out.CAPEM, &out.Enabled, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &out, err
}

func (p *PGStore) ListClusters(ctx context.Context) ([]ClusterRecord, error) {
	rows, err := p.pool.Query(ctx, `SELECT name, display_name, api_url, region, ca_pem, enabled, created_at, updated_at FROM clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClusterRecord
	for rows.Next() {
		var c ClusterRecord
		if err := rows.Scan(&c.Name, &c.DisplayName, &c.APIURL, &c.Region, &c.CAPEM, &c.Enabled, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PGStore) DeleteCluster(ctx context.Context, name string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM clusters WHERE name = $1`, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGStore) UpsertUser(ctx context.Context, u auth.User) (*auth.User, error) {
	wsJSON, _ := json.Marshal(u.Workspaces)
	grpJSON, _ := json.Marshal(u.Groups)
	const q = `
INSERT INTO users (username, display_name, email, role, workspaces_json, groups_json, password_hash, disabled, updated_at)
VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7, $8, NOW())
ON CONFLICT (username) DO UPDATE SET
  display_name = EXCLUDED.display_name,
  email = EXCLUDED.email,
  role = EXCLUDED.role,
  workspaces_json = EXCLUDED.workspaces_json,
  groups_json = EXCLUDED.groups_json,
  password_hash = CASE WHEN EXCLUDED.password_hash = '' THEN users.password_hash ELSE EXCLUDED.password_hash END,
  disabled = EXCLUDED.disabled,
  updated_at = NOW()
RETURNING username, display_name, email, role, workspaces_json, groups_json, password_hash, disabled, created_at, updated_at`
	var out auth.User
	var rawWS, rawGrp []byte
	err := p.pool.QueryRow(ctx, q, u.Username, u.DisplayName, u.Email, u.Role, string(wsJSON), string(grpJSON), u.PasswordHash, u.Disabled).
		Scan(&out.Username, &out.DisplayName, &out.Email, &out.Role, &rawWS, &rawGrp, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawWS, &out.Workspaces)
	_ = json.Unmarshal(rawGrp, &out.Groups)
	return &out, nil
}

func (p *PGStore) GetUser(ctx context.Context, username string) (*auth.User, error) {
	var out auth.User
	var rawWS, rawGrp []byte
	err := p.pool.QueryRow(ctx, `SELECT username, display_name, email, role, workspaces_json, groups_json, password_hash, disabled, created_at, updated_at FROM users WHERE username = $1`, username).
		Scan(&out.Username, &out.DisplayName, &out.Email, &out.Role, &rawWS, &rawGrp, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawWS, &out.Workspaces)
	_ = json.Unmarshal(rawGrp, &out.Groups)
	return &out, nil
}

func (p *PGStore) ListUsers(ctx context.Context, workspace, role string) ([]auth.User, error) {
	rows, err := p.pool.Query(ctx, `SELECT username, display_name, email, role, workspaces_json, groups_json, password_hash, disabled, created_at, updated_at FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.User
	for rows.Next() {
		var u auth.User
		var rawWS, rawGrp []byte
		if err := rows.Scan(&u.Username, &u.DisplayName, &u.Email, &u.Role, &rawWS, &rawGrp, &u.PasswordHash, &u.Disabled, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawWS, &u.Workspaces)
		_ = json.Unmarshal(rawGrp, &u.Groups)
		if workspace != "" && !containsStr(u.Workspaces, workspace) {
			continue
		}
		if role != "" && u.Role != role {
			continue
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func (p *PGStore) DeleteUser(ctx context.Context, username string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM users WHERE username = $1`, username)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGStore) CreateAPIKey(ctx context.Context, k auth.APIKey) error {
	wsJSON, _ := json.Marshal(k.Workspaces)
	_, err := p.pool.Exec(ctx, `INSERT INTO api_keys (key_id, username, prefix, token_hash, role, workspaces_json, revoked) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7)`,
		k.KeyID, k.Username, k.Prefix, k.TokenHash, k.Role, string(wsJSON), k.Revoked)
	return err
}

func (p *PGStore) LookupAPIKeyByHash(ctx context.Context, tokenHash string) (*auth.APIKey, error) {
	var k auth.APIKey
	var rawWS []byte
	err := p.pool.QueryRow(ctx, `SELECT key_id, username, prefix, token_hash, role, workspaces_json, revoked, created_at FROM api_keys WHERE token_hash = $1`, tokenHash).
		Scan(&k.KeyID, &k.Username, &k.Prefix, &k.TokenHash, &k.Role, &rawWS, &k.Revoked, &k.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawWS, &k.Workspaces)
	return &k, nil
}

func (p *PGStore) ListAPIKeys(ctx context.Context, username string) ([]auth.APIKey, error) {
	q := `SELECT key_id, username, prefix, token_hash, role, workspaces_json, revoked, created_at FROM api_keys`
	var rows pgx.Rows
	var err error
	if username != "" {
		rows, err = p.pool.Query(ctx, q+` WHERE username = $1 ORDER BY key_id`, username)
	} else {
		rows, err = p.pool.Query(ctx, q+` ORDER BY key_id`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.APIKey
	for rows.Next() {
		var k auth.APIKey
		var rawWS []byte
		if err := rows.Scan(&k.KeyID, &k.Username, &k.Prefix, &k.TokenHash, &k.Role, &rawWS, &k.Revoked, &k.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawWS, &k.Workspaces)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (p *PGStore) RevokeAPIKey(ctx context.Context, keyID string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE api_keys SET revoked = TRUE WHERE key_id = $1`, keyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *PGStore) EnsureWallet(ctx context.Context, workspace, owner, currency string) (*WalletRecord, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	w, err := p.ensureWalletTx(ctx, tx, workspace, owner, currency)
	if err != nil {
		return nil, err
	}
	return w, tx.Commit(ctx)
}

func (p *PGStore) ensureWalletTx(ctx context.Context, tx pgx.Tx, workspace, owner, currency string) (*WalletRecord, error) {
	id := wallet.WalletName(workspace, owner)
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "CNY"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO wallets (id, workspace, owner, currency, balance) VALUES ($1,$2,$3,$4,0) ON CONFLICT (id) DO NOTHING`, id, workspace, owner, cur); err != nil {
		return nil, err
	}
	var out WalletRecord
	var low, limit *string
	err := tx.QueryRow(ctx, `SELECT id, workspace, owner, currency, balance::text, low_balance_threshold::text, purchase_limit::text, suspended, updated_at FROM wallets WHERE id = $1 FOR UPDATE`, id).
		Scan(&out.ID, &out.Workspace, &out.Owner, &out.Currency, &out.Balance, &low, &limit, &out.Suspended, &out.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if low != nil {
		out.LowBalanceThreshold = *low
	}
	if limit != nil {
		out.PurchaseLimit = *limit
	}
	if norm, err := wallet.Parse(out.Balance); err == nil {
		out.Balance = wallet.Format(norm)
	}
	return &out, nil
}

func (p *PGStore) GetWallet(ctx context.Context, workspace, owner string) (*WalletRecord, error) {
	var out WalletRecord
	var low, limit *string
	err := p.pool.QueryRow(ctx, `SELECT id, workspace, owner, currency, balance::text, low_balance_threshold::text, purchase_limit::text, suspended, updated_at FROM wallets WHERE id = $1`, wallet.WalletName(workspace, owner)).
		Scan(&out.ID, &out.Workspace, &out.Owner, &out.Currency, &out.Balance, &low, &limit, &out.Suspended, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if low != nil {
		out.LowBalanceThreshold = *low
	}
	if limit != nil {
		out.PurchaseLimit = *limit
	}
	if norm, err := wallet.Parse(out.Balance); err == nil {
		out.Balance = wallet.Format(norm)
	}
	return &out, nil
}

func (p *PGStore) ListWallets(ctx context.Context, workspace string) ([]WalletRecord, error) {
	q := `SELECT id, workspace, owner, currency, balance::text, low_balance_threshold::text, purchase_limit::text, suspended, updated_at FROM wallets`
	var rows pgx.Rows
	var err error
	if workspace != "" {
		rows, err = p.pool.Query(ctx, q+` WHERE workspace = $1 ORDER BY workspace, owner`, workspace)
	} else {
		rows, err = p.pool.Query(ctx, q+` ORDER BY workspace, owner`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WalletRecord
	for rows.Next() {
		var w WalletRecord
		var low, limit *string
		if err := rows.Scan(&w.ID, &w.Workspace, &w.Owner, &w.Currency, &w.Balance, &low, &limit, &w.Suspended, &w.UpdatedAt); err != nil {
			return nil, err
		}
		if low != nil {
			w.LowBalanceThreshold = *low
		}
		if limit != nil {
			w.PurchaseLimit = *limit
		}
		if norm, err := wallet.Parse(w.Balance); err == nil {
			w.Balance = wallet.Format(norm)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (p *PGStore) ApplyWalletEntry(ctx context.Context, in ApplyWalletInput) (*WalletRecord, *WalletTransaction, bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	w, wt, dup, err := p.applyWalletTx(ctx, tx, in)
	if err != nil {
		return nil, nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, false, err
	}
	return w, wt, dup, nil
}

func (p *PGStore) applyWalletTx(ctx context.Context, tx pgx.Tx, in ApplyWalletInput) (*WalletRecord, *WalletTransaction, bool, error) {
	w, err := p.ensureWalletTx(ctx, tx, in.Workspace, in.Owner, in.Currency)
	if err != nil {
		return nil, nil, false, err
	}
	if in.EntryID != "" {
		var existing WalletTransaction
		err := tx.QueryRow(ctx, `SELECT id, entry_id, wallet_id, workspace, owner, tx_type, amount::text, currency, balance_before::text, balance_after::text, reason, operator, order_ref, created_at FROM wallet_transactions WHERE entry_id = $1`, in.EntryID).
			Scan(&existing.ID, &existing.EntryID, &existing.WalletID, &existing.Workspace, &existing.Owner, &existing.Type, &existing.Amount, &existing.Currency, &existing.BalanceBefore, &existing.BalanceAfter, &existing.Reason, &existing.Operator, &existing.OrderRef, &existing.CreatedAt)
		if err == nil {
			return w, &existing, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, false, err
		}
	}

	if in.Currency != "" {
		w.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	}
	if in.LowBalanceThreshold != nil {
		w.LowBalanceThreshold = *in.LowBalanceThreshold
	}
	if in.PurchaseLimit != nil {
		w.PurchaseLimit = *in.PurchaseLimit
	}
	if in.Suspended != nil {
		w.Suspended = *in.Suspended
	}

	before := w.Balance
	after := w.Balance
	txType := in.Type
	amt := in.Amount

	switch in.Type {
	case wallet.Credit, wallet.Refund:
		res, _, err := wallet.Apply(w.Balance, nil, wallet.Entry{ID: in.EntryID, Type: in.Type, Amount: in.Amount})
		if err != nil {
			return nil, nil, false, err
		}
		before, after = res.BalanceBefore, res.Balance
	case wallet.Debit:
		if in.AllowOverdraft {
			b, a, err := wallet.ApplyUsageDebit(w.Balance, in.Amount)
			if err != nil {
				return nil, nil, false, err
			}
			before, after = b, a
		} else {
			res, _, err := wallet.Apply(w.Balance, nil, wallet.Entry{ID: in.EntryID, Type: wallet.Debit, Amount: in.Amount})
			if err != nil {
				return nil, nil, false, err
			}
			before, after = res.BalanceBefore, res.Balance
		}
	case "set":
		parsed, err := wallet.Parse(in.Amount)
		if err != nil || parsed.Sign() < 0 {
			return nil, nil, false, fmt.Errorf("%w: target balance must be >= 0", wallet.ErrInvalidAmount)
		}
		after = wallet.Format(parsed)
		cmp, _ := wallet.Cmp(after, before)
		if cmp >= 0 {
			txType = wallet.Credit
			amt, _ = wallet.Sub(after, before)
		} else {
			txType = wallet.Debit
			amt, _ = wallet.Sub(before, after)
		}
	case "":
		_, err := tx.Exec(ctx, `UPDATE wallets SET currency=$2, low_balance_threshold=NULLIF($3,'')::numeric, purchase_limit=NULLIF($4,'')::numeric, suspended=$5, updated_at=NOW() WHERE id=$1`,
			w.ID, w.Currency, w.LowBalanceThreshold, w.PurchaseLimit, w.Suspended)
		return w, &WalletTransaction{}, false, err
	default:
		return nil, nil, false, fmt.Errorf("%w: unknown wallet op %q", wallet.ErrInvalidAmount, in.Type)
	}

	if _, err := tx.Exec(ctx, `UPDATE wallets SET currency=$2, balance=$3::numeric, low_balance_threshold=NULLIF($4,'')::numeric, purchase_limit=NULLIF($5,'')::numeric, suspended=$6, updated_at=NOW() WHERE id=$1`,
		w.ID, w.Currency, after, w.LowBalanceThreshold, w.PurchaseLimit, w.Suspended); err != nil {
		return nil, nil, false, err
	}
	w.Balance = after

	entryID := in.EntryID
	if entryID == "" {
		entryID = fmt.Sprintf("entry-%d", time.Now().UnixNano())
	}
	txID := fmt.Sprintf("tx-%d", time.Now().UnixNano())
	var outTx WalletTransaction
	err = tx.QueryRow(ctx, `INSERT INTO wallet_transactions (id, entry_id, wallet_id, workspace, owner, tx_type, amount, currency, balance_before, balance_after, reason, operator, order_ref) VALUES ($1,$2,$3,$4,$5,$6,$7::numeric,$8,$9::numeric,$10::numeric,$11,$12,$13) RETURNING id, entry_id, wallet_id, workspace, owner, tx_type, amount::text, currency, balance_before::text, balance_after::text, reason, operator, order_ref, created_at`,
		txID, entryID, w.ID, w.Workspace, w.Owner, txType, amt, w.Currency, before, after, in.Reason, in.Operator, in.OrderRef).
		Scan(&outTx.ID, &outTx.EntryID, &outTx.WalletID, &outTx.Workspace, &outTx.Owner, &outTx.Type, &outTx.Amount, &outTx.Currency, &outTx.BalanceBefore, &outTx.BalanceAfter, &outTx.Reason, &outTx.Operator, &outTx.OrderRef, &outTx.CreatedAt)
	if err != nil {
		return nil, nil, false, err
	}
	if w.Owner == "" {
		if r, parseErr := wallet.Parse(w.Balance); parseErr == nil {
			shouldSuspend := r.Sign() <= 0
			if shouldSuspend {
				_, _ = tx.Exec(ctx, `INSERT INTO workspace_suspensions (workspace, cluster, suspended, reason, synced, updated_at) SELECT $1, name, TRUE, 'insufficient_balance', FALSE, NOW() FROM clusters WHERE enabled = TRUE ON CONFLICT (workspace, cluster) DO UPDATE SET suspended = TRUE, reason = 'insufficient_balance', synced = CASE WHEN workspace_suspensions.suspended = TRUE THEN workspace_suspensions.synced ELSE FALSE END, updated_at = NOW()`, w.Workspace)
			} else {
				_, _ = tx.Exec(ctx, `UPDATE workspace_suspensions SET suspended = FALSE, reason = 'balance_restored', synced = FALSE, updated_at = NOW() WHERE workspace = $1 AND suspended = TRUE`, w.Workspace)
			}
		}
	}
	return w, &outTx, false, nil
}

func (p *PGStore) TransferWallet(ctx context.Context, workspace, toOwner, amount, entryID, operator, reason string) (*WalletRecord, *WalletRecord, error) {
	if strings.TrimSpace(toOwner) == "" {
		return nil, nil, fmt.Errorf("%w: destination owner is required", wallet.ErrInvalidAmount)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	src, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
		Workspace: workspace, Owner: "", Currency: "CNY", Type: wallet.Debit,
		Amount: amount, EntryID: entryID + ":out", Operator: operator, Reason: reason,
	})
	if err != nil {
		return nil, nil, err
	}
	dst, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
		Workspace: workspace, Owner: toOwner, Currency: src.Currency, Type: wallet.Credit,
		Amount: amount, EntryID: entryID + ":in", Operator: operator, Reason: reason,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return src, dst, nil
}

func (p *PGStore) ListWalletTransactions(ctx context.Context, workspace, owner string, limit int) ([]WalletTransaction, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT id, entry_id, wallet_id, workspace, owner, tx_type, amount::text, currency, balance_before::text, balance_after::text, reason, operator, order_ref, created_at FROM wallet_transactions WHERE ($1 = '' OR workspace = $1) AND ($2 = '' OR owner = $2) ORDER BY created_at DESC LIMIT $3`, workspace, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WalletTransaction
	for rows.Next() {
		var t WalletTransaction
		if err := rows.Scan(&t.ID, &t.EntryID, &t.WalletID, &t.Workspace, &t.Owner, &t.Type, &t.Amount, &t.Currency, &t.BalanceBefore, &t.BalanceAfter, &t.Reason, &t.Operator, &t.OrderRef, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *PGStore) UpsertPricingRule(ctx context.Context, r pricing.Rule) (*pricing.Rule, error) {
	if r.ID == "" {
		r.ID = pricing.RuleID(r.Metric, r.Cluster, r.ResourcePool, r.InstanceType, r.BillingMode)
	}
	if r.Currency == "" {
		r.Currency = "CNY"
	}
	const q = `
INSERT INTO pricing_rules (id, metric, cluster, resource_pool, instance_type, billing_mode, unit_price, currency, description, effective_from, effective_to, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7::numeric,$8,$9,$10,$11,NOW())
ON CONFLICT (id) DO UPDATE SET
  unit_price = EXCLUDED.unit_price,
  currency = EXCLUDED.currency,
  description = EXCLUDED.description,
  effective_from = EXCLUDED.effective_from,
  effective_to = EXCLUDED.effective_to,
  updated_at = NOW()
RETURNING id, metric, cluster, resource_pool, instance_type, billing_mode, unit_price::text, currency, description, effective_from, effective_to, updated_at`
	var out pricing.Rule
	err := p.pool.QueryRow(ctx, q, r.ID, r.Metric, r.Cluster, r.ResourcePool, r.InstanceType, r.BillingMode, r.UnitPrice, r.Currency, r.Description, r.EffectiveFrom, r.EffectiveTo).
		Scan(&out.ID, &out.Metric, &out.Cluster, &out.ResourcePool, &out.InstanceType, &out.BillingMode, &out.UnitPrice, &out.Currency, &out.Description, &out.EffectiveFrom, &out.EffectiveTo, &out.UpdatedAt)
	return &out, err
}

func (p *PGStore) GetPricingRule(ctx context.Context, id string) (*pricing.Rule, error) {
	var out pricing.Rule
	err := p.pool.QueryRow(ctx, `SELECT id, metric, cluster, resource_pool, instance_type, billing_mode, unit_price::text, currency, description, effective_from, effective_to, updated_at FROM pricing_rules WHERE id = $1`, id).
		Scan(&out.ID, &out.Metric, &out.Cluster, &out.ResourcePool, &out.InstanceType, &out.BillingMode, &out.UnitPrice, &out.Currency, &out.Description, &out.EffectiveFrom, &out.EffectiveTo, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &out, err
}

func (p *PGStore) ListPricingRules(ctx context.Context, metric, cluster, pool, instanceType string) ([]pricing.Rule, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, metric, cluster, resource_pool, instance_type, billing_mode, unit_price::text, currency, description, effective_from, effective_to, updated_at FROM pricing_rules WHERE ($1='' OR metric=$1) AND ($2='' OR cluster=$2) AND ($3='' OR resource_pool=$3) AND ($4='' OR instance_type=$4) ORDER BY id`, metric, cluster, pool, instanceType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pricing.Rule
	for rows.Next() {
		var r pricing.Rule
		if err := rows.Scan(&r.ID, &r.Metric, &r.Cluster, &r.ResourcePool, &r.InstanceType, &r.BillingMode, &r.UnitPrice, &r.Currency, &r.Description, &r.EffectiveFrom, &r.EffectiveTo, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGStore) DeletePricingRule(ctx context.Context, id string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM pricing_rules WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func enqueueOutboxTx(ctx context.Context, tx pgx.Tx, eventType, cluster, aggID, idemKey string, payload map[string]any) error {
	raw, _ := json.Marshal(payload)
	_, err := tx.Exec(ctx, `INSERT INTO outbox_events (event_type, cluster, aggregate_id, idempotency_key, payload_json) VALUES ($1,$2,$3,$4,$5::jsonb) ON CONFLICT (idempotency_key) DO NOTHING`,
		eventType, cluster, aggID, idemKey, string(raw))
	return err
}

func (p *PGStore) CreatePoolOrderWithDebit(ctx context.Context, in CreateOrderInput) (*order.Record, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ord := in.Order
	if existing, err := p.getPoolOrderTx(ctx, tx, "", ord.ID); err == nil {
		return existing, tx.Commit(ctx)
	}

	owner := ""
	if ord.Payer == order.PayerMember {
		owner = ord.PayerName
	}
	w, err := p.ensureWalletTx(ctx, tx, ord.Workspace, owner, ord.Currency)
	if err != nil {
		return nil, err
	}
	if w.Suspended {
		return nil, fmt.Errorf("wallet %s is suspended", w.ID)
	}
	if w.PurchaseLimit != "" {
		if cmp, err := wallet.Cmp(ord.TotalPrice, w.PurchaseLimit); err == nil && cmp > 0 {
			return nil, fmt.Errorf("order total %s exceeds wallet purchase limit %s", ord.TotalPrice, w.PurchaseLimit)
		}
	}
	if _, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
		Workspace: ord.Workspace, Owner: owner, Currency: ord.Currency, Type: wallet.Debit,
		Amount: ord.TotalPrice, EntryID: in.EntryID, Operator: in.Operator, Reason: in.Reason, OrderRef: ord.ID,
	}); err != nil {
		return nil, err
	}

	nodesJSON, _ := json.Marshal(ord.AllocatedNodes)
	const q = `INSERT INTO pool_orders (id, workspace, cluster, pool_name, display_name, mode, instance_type, node_count, duration_days, payer, payer_name, wallet_id, currency, unit_price, total_price, charged_amount, phase, allocated_nodes_json)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::numeric,$15::numeric,$15::numeric,$16,$17::jsonb)
RETURNING created_at, updated_at`
	ord.WalletID = w.ID
	ord.ChargedAmount = ord.TotalPrice
	ord.Phase = order.PhaseProvisioning
	if err := tx.QueryRow(ctx, q, ord.ID, ord.Workspace, ord.Cluster, ord.PoolName, ord.DisplayName, ord.Mode, ord.InstanceType, ord.NodeCount, ord.DurationDays, ord.Payer, ord.PayerName, ord.WalletID, ord.Currency, ord.UnitPrice, ord.TotalPrice, ord.Phase, string(nodesJSON)).
		Scan(&ord.CreatedAt, &ord.UpdatedAt); err != nil {
		return nil, err
	}
	if err := enqueueOutboxTx(ctx, tx, EventProvisionPool, ord.Cluster, ord.ID, "provision:"+ord.ID, map[string]any{
		"orderId":      ord.ID,
		"workspace":    ord.Workspace,
		"poolName":     ord.PoolName,
		"displayName":  ord.DisplayName,
		"mode":         ord.Mode,
		"instanceType": ord.InstanceType,
		"nodeCount":    ord.NodeCount,
	}); err != nil {
		return nil, err
	}
	return &ord, tx.Commit(ctx)
}

func (p *PGStore) getPoolOrderTx(ctx context.Context, tx pgx.Tx, workspace, id string) (*order.Record, error) {
	var o order.Record
	var rawNodes []byte
	err := tx.QueryRow(ctx, `SELECT id, workspace, cluster, pool_name, display_name, mode, instance_type, node_count, duration_days, payer, payer_name, wallet_id, currency, unit_price::text, total_price::text, charged_amount::text, refunded_amount::text, phase, allocated_nodes_json, reason, starts_at, expires_at, cancel_requested, created_at, updated_at FROM pool_orders WHERE id = $1 AND ($2 = '' OR workspace = $2)`, id, workspace).
		Scan(&o.ID, &o.Workspace, &o.Cluster, &o.PoolName, &o.DisplayName, &o.Mode, &o.InstanceType, &o.NodeCount, &o.DurationDays, &o.Payer, &o.PayerName, &o.WalletID, &o.Currency, &o.UnitPrice, &o.TotalPrice, &o.ChargedAmount, &o.RefundedAmount, &o.Phase, &rawNodes, &o.Reason, &o.StartsAt, &o.ExpiresAt, &o.CancelRequested, &o.CreatedAt, &o.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawNodes, &o.AllocatedNodes)
	return &o, nil
}

func (p *PGStore) GetPoolOrder(ctx context.Context, workspace, id string) (*order.Record, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return p.getPoolOrderTx(ctx, tx, workspace, id)
}

func (p *PGStore) ListPoolOrders(ctx context.Context, workspace string) ([]order.Record, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, workspace, cluster, pool_name, display_name, mode, instance_type, node_count, duration_days, payer, payer_name, wallet_id, currency, unit_price::text, total_price::text, charged_amount::text, refunded_amount::text, phase, allocated_nodes_json, reason, starts_at, expires_at, cancel_requested, created_at, updated_at FROM pool_orders WHERE ($1 = '' OR workspace = $1) ORDER BY created_at DESC`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []order.Record
	for rows.Next() {
		var o order.Record
		var rawNodes []byte
		if err := rows.Scan(&o.ID, &o.Workspace, &o.Cluster, &o.PoolName, &o.DisplayName, &o.Mode, &o.InstanceType, &o.NodeCount, &o.DurationDays, &o.Payer, &o.PayerName, &o.WalletID, &o.Currency, &o.UnitPrice, &o.TotalPrice, &o.ChargedAmount, &o.RefundedAmount, &o.Phase, &rawNodes, &o.Reason, &o.StartsAt, &o.ExpiresAt, &o.CancelRequested, &o.CreatedAt, &o.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawNodes, &o.AllocatedNodes)
		out = append(out, o)
	}
	return out, rows.Err()
}

func (p *PGStore) ListActiveOrPendingOrders(ctx context.Context) ([]order.Record, error) {
	all, err := p.ListPoolOrders(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []order.Record
	for _, o := range all {
		if o.Phase == order.PhasePending || o.Phase == order.PhaseProvisioning || o.Phase == order.PhaseActive {
			out = append(out, o)
		}
	}
	return out, nil
}

func (p *PGStore) RenewPoolOrderWithDebit(ctx context.Context, workspace, id string, addDays int32, addAmount, entryID, operator string) (*order.Record, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	o, err := p.getPoolOrderTx(ctx, tx, workspace, id)
	if err != nil {
		return nil, err
	}
	if o.Phase != order.PhaseActive {
		return nil, fmt.Errorf("%w: only Active orders can be renewed (phase=%s)", order.ErrInvalidRequest, o.Phase)
	}
	owner := ""
	if o.Payer == order.PayerMember {
		owner = o.PayerName
	}
	if _, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
		Workspace: o.Workspace, Owner: owner, Currency: o.Currency, Type: wallet.Debit,
		Amount: addAmount, EntryID: entryID, Operator: operator, Reason: fmt.Sprintf("renew %s +%dd", o.ID, addDays), OrderRef: o.ID,
	}); err != nil {
		return nil, err
	}
	o.DurationDays += addDays
	if o.ExpiresAt != nil {
		exp := o.ExpiresAt.Add(time.Duration(addDays) * 24 * time.Hour)
		o.ExpiresAt = &exp
	}
	o.TotalPrice, _ = wallet.Add(o.TotalPrice, addAmount)
	o.ChargedAmount, _ = wallet.Add(o.ChargedAmount, addAmount)
	if _, err := tx.Exec(ctx, `UPDATE pool_orders SET duration_days=$2, expires_at=$3, total_price=$4::numeric, charged_amount=$5::numeric, updated_at=NOW() WHERE id=$1`,
		o.ID, o.DurationDays, o.ExpiresAt, o.TotalPrice, o.ChargedAmount); err != nil {
		return nil, err
	}
	return o, tx.Commit(ctx)
}

func (p *PGStore) CancelPoolOrderWithRefund(ctx context.Context, workspace, id, operator, reason string, now time.Time) (*order.Record, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	o, err := p.getPoolOrderTx(ctx, tx, workspace, id)
	if err != nil {
		return nil, err
	}
	if o.Phase == order.PhaseCancelled || o.Phase == order.PhaseFailed || o.Phase == order.PhaseExpired {
		return o, tx.Commit(ctx)
	}
	remHours := order.RemainingWholeHours(o.StartsAt, o.ExpiresAt, int64(o.DurationDays)*order.HoursPerDay, now)
	if o.Phase != order.PhaseActive {
		remHours = int64(o.DurationDays) * order.HoursPerDay
	}
	refundAmt, err := order.ProratedRefund(o.ChargedAmount, int64(o.DurationDays)*order.HoursPerDay, remHours)
	if err != nil {
		return nil, err
	}
	if pos, _ := wallet.Positive(refundAmt); pos {
		owner := ""
		if o.Payer == order.PayerMember {
			owner = o.PayerName
		}
		if _, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
			Workspace: o.Workspace, Owner: owner, Currency: o.Currency, Type: wallet.Refund,
			Amount: refundAmt, EntryID: "cancel-refund:" + o.ID, Operator: operator, Reason: reason, OrderRef: o.ID,
		}); err != nil {
			return nil, err
		}
	}
	o.Phase = order.PhaseCancelled
	o.CancelRequested = true
	o.RefundedAmount = refundAmt
	o.Reason = reason
	if _, err := tx.Exec(ctx, `UPDATE pool_orders SET phase=$2, cancel_requested=TRUE, refunded_amount=$3::numeric, reason=$4, updated_at=NOW() WHERE id=$1`,
		o.ID, o.Phase, refundAmt, reason); err != nil {
		return nil, err
	}
	if err := enqueueOutboxTx(ctx, tx, EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":cancel", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	}); err != nil {
		return nil, err
	}
	return o, tx.Commit(ctx)
}

func (p *PGStore) MarkPoolOrderActive(ctx context.Context, id string, allocatedNodes []string, startsAt, expiresAt time.Time) error {
	rawNodes, _ := json.Marshal(allocatedNodes)
	_, err := p.pool.Exec(ctx, `UPDATE pool_orders SET phase=$2, allocated_nodes_json=$3::jsonb, starts_at=$4, expires_at=$5, reason='', updated_at=NOW() WHERE id=$1 AND phase IN ('Pending','Provisioning','Active')`,
		id, order.PhaseActive, string(rawNodes), startsAt, expiresAt)
	return err
}

func (p *PGStore) MarkPoolOrderFailedAndRefund(ctx context.Context, id, reason string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	o, err := p.getPoolOrderTx(ctx, tx, "", id)
	if err != nil {
		return err
	}
	if o.Phase == order.PhaseCancelled || o.Phase == order.PhaseFailed || o.Phase == order.PhaseExpired {
		return tx.Commit(ctx)
	}
	if pos, _ := wallet.Positive(o.ChargedAmount); pos {
		owner := ""
		if o.Payer == order.PayerMember {
			owner = o.PayerName
		}
		if _, _, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
			Workspace: o.Workspace, Owner: owner, Currency: o.Currency, Type: wallet.Refund,
			Amount: o.ChargedAmount, EntryID: "fail-refund:" + o.ID, Operator: "system", Reason: reason, OrderRef: o.ID,
		}); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pool_orders SET phase=$2, refunded_amount=charged_amount, reason=$3, updated_at=NOW() WHERE id=$1`, id, order.PhaseFailed, reason); err != nil {
		return err
	}
	if err := enqueueOutboxTx(ctx, tx, EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":fail", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PGStore) MarkPoolOrderExpired(ctx context.Context, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	o, err := p.getPoolOrderTx(ctx, tx, "", id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pool_orders SET phase=$2, reason='expired', updated_at=NOW() WHERE id=$1 AND phase='Active'`, id, order.PhaseExpired); err != nil {
		return err
	}
	if err := enqueueOutboxTx(ctx, tx, EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":expire", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PGStore) ClaimDueOutboxEvents(ctx context.Context, now time.Time, limit int) ([]OutboxEvent, error) {
	if limit <= 0 {
		limit = 32
	}
	rows, err := p.pool.Query(ctx, `SELECT id, event_type, cluster, aggregate_id, idempotency_key, payload_json, attempts, next_attempt_at, last_error, status, created_at, updated_at FROM outbox_events WHERE status = 'pending' AND next_attempt_at <= $1 ORDER BY id LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEvent
	for rows.Next() {
		var ev OutboxEvent
		var rawPayload []byte
		if err := rows.Scan(&ev.ID, &ev.EventType, &ev.Cluster, &ev.AggregateID, &ev.IdempotencyKey, &rawPayload, &ev.Attempts, &ev.NextAttemptAt, &ev.LastError, &ev.Status, &ev.CreatedAt, &ev.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawPayload, &ev.Payload)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (p *PGStore) MarkOutboxDone(ctx context.Context, id int64) error {
	_, err := p.pool.Exec(ctx, `UPDATE outbox_events SET status='done', updated_at=NOW() WHERE id=$1`, id)
	return err
}

func (p *PGStore) MarkOutboxRetry(ctx context.Context, id int64, errMsg string, nextAttempt time.Time, dead bool) error {
	st := OutboxPending
	if dead {
		st = OutboxDead
	}
	_, err := p.pool.Exec(ctx, `UPDATE outbox_events SET attempts=attempts+1, last_error=$2, next_attempt_at=$3, status=$4, updated_at=NOW() WHERE id=$1`, id, errMsg, nextAttempt, st)
	return err
}

func (p *PGStore) GetMeteringCursor(ctx context.Context, cluster string) (*MeteringCursor, error) {
	var c MeteringCursor
	err := p.pool.QueryRow(ctx, `SELECT cluster, next_page_token, last_window_end, updated_at FROM metering_cursors WHERE cluster = $1`, cluster).
		Scan(&c.Cluster, &c.NextPageToken, &c.LastWindowEnd, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return &MeteringCursor{Cluster: cluster}, nil
	}
	return &c, err
}

func (p *PGStore) SaveMeteringCursor(ctx context.Context, c MeteringCursor) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO metering_cursors (cluster, next_page_token, last_window_end, updated_at) VALUES ($1,$2,$3,NOW()) ON CONFLICT (cluster) DO UPDATE SET next_page_token=EXCLUDED.next_page_token, last_window_end=EXCLUDED.last_window_end, updated_at=NOW()`,
		c.Cluster, c.NextPageToken, c.LastWindowEnd)
	return err
}

func (p *PGStore) IngestAndRateUsage(ctx context.Context, rec RawUsageRecord, rules []pricing.Rule) (*BillingCharge, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	extJSON, _ := json.Marshal(rec.ExternalLabels)
	var prevBilled string
	err = tx.QueryRow(ctx, `SELECT billed_quantity::text FROM raw_usage_records WHERE cluster=$1 AND record_id=$2 FOR UPDATE`, rec.Cluster, rec.RecordID).Scan(&prevBilled)
	if errors.Is(err, pgx.ErrNoRows) {
		prevBilled = "0"
		if _, insErr := tx.Exec(ctx, `INSERT INTO raw_usage_records (cluster, record_id, workspace, workload_kind, workload_name, metric, quantity, billed_quantity, billing_mode, instance_type, resource_pool, external_labels, window_start, window_end) VALUES ($1,$2,$3,$4,$5,$6,$7::numeric,0,$8,$9,$10,$11::jsonb,$12,$13)`,
			rec.Cluster, rec.RecordID, rec.Workspace, rec.WorkloadKind, rec.WorkloadName, rec.Metric, rec.Quantity, rec.BillingMode, rec.InstanceType, rec.ResourcePool, string(extJSON), rec.WindowStart, rec.WindowEnd); insErr != nil {
			return nil, insErr
		}
	} else if err != nil {
		return nil, err
	}

	newQ, ok1 := new(big.Rat).SetString(strings.TrimSpace(rec.Quantity))
	prevQ, ok2 := new(big.Rat).SetString(strings.TrimSpace(prevBilled))
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("invalid quantity for usage record %s/%s", rec.Cluster, rec.RecordID)
	}
	delta := new(big.Rat).Sub(newQ, prevQ)
	if delta.Sign() <= 0 {
		return nil, tx.Commit(ctx)
	}
	deltaStr := strings.TrimRight(strings.TrimRight(delta.FloatString(8), "0"), ".")
	if deltaStr == "" || deltaStr == "0" {
		return nil, tx.Commit(ctx)
	}
	if rec.BillingMode == "subscription" || rec.BillingMode == "free" {
		if _, err := tx.Exec(ctx, `UPDATE raw_usage_records SET quantity=$3::numeric, billed_quantity=$3::numeric, window_end=$4, pulled_at=NOW() WHERE cluster=$1 AND record_id=$2`, rec.Cluster, rec.RecordID, rec.Quantity, rec.WindowEnd); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}

	rule := pricing.SelectRule(rules, pricing.Query{
		Metric:       rec.Metric,
		Cluster:      rec.Cluster,
		ResourcePool: rec.ResourcePool,
		InstanceType: rec.InstanceType,
		BillingMode:  rec.BillingMode,
		At:           rec.WindowStart,
	})
	if rule == nil {
		_, err = tx.Exec(ctx, `UPDATE raw_usage_records SET quantity=$3::numeric, window_end=$4, pulled_at=NOW() WHERE cluster=$1 AND record_id=$2`, rec.Cluster, rec.RecordID, rec.Quantity, rec.WindowEnd)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	amount, err := pricing.RateUsage(deltaStr, rule.UnitPrice)
	if err != nil {
		return nil, err
	}
	chargeKey := fmt.Sprintf("%s:%s:%s->%s", rec.Cluster, rec.RecordID, prevBilled, rec.Quantity)
	var walletTxID string
	if pos, _ := wallet.Positive(amount); pos {
		_, wtx, _, err := p.applyWalletTx(ctx, tx, ApplyWalletInput{
			Workspace:      rec.Workspace,
			Currency:       rule.Currency,
			Type:           wallet.Debit,
			Amount:         amount,
			EntryID:        "usage:" + chargeKey,
			Reason:         fmt.Sprintf("usage %s (%s %s)", rec.RecordID, deltaStr, rec.Metric),
			Operator:       "system:rater",
			AllowOverdraft: true,
		})
		if err != nil {
			return nil, err
		}
		walletTxID = wtx.ID
	}
	if _, err := tx.Exec(ctx, `UPDATE raw_usage_records SET quantity=$3::numeric, billed_quantity=$3::numeric, window_end=$4, pulled_at=NOW() WHERE cluster=$1 AND record_id=$2`, rec.Cluster, rec.RecordID, rec.Quantity, rec.WindowEnd); err != nil {
		return nil, err
	}
	var out BillingCharge
	err = tx.QueryRow(ctx, `INSERT INTO billing_charges (charge_key, cluster, record_id, workspace, metric, delta_quantity, unit_price, amount, currency, rule_id, wallet_tx_id) VALUES ($1,$2,$3,$4,$5,$6::numeric,$7::numeric,$8::numeric,$9,$10,$11) ON CONFLICT (charge_key) DO UPDATE SET charge_key=EXCLUDED.charge_key RETURNING charge_key, cluster, record_id, workspace, metric, delta_quantity::text, unit_price::text, amount::text, currency, rule_id, wallet_tx_id, charged_at`,
		chargeKey, rec.Cluster, rec.RecordID, rec.Workspace, rec.Metric, deltaStr, rule.UnitPrice, amount, rule.Currency, rule.ID, walletTxID).
		Scan(&out.ChargeKey, &out.Cluster, &out.RecordID, &out.Workspace, &out.Metric, &out.DeltaQuantity, &out.UnitPrice, &out.Amount, &out.Currency, &out.RuleID, &out.WalletTxID, &out.ChargedAt)
	if err != nil {
		return nil, err
	}
	return &out, tx.Commit(ctx)
}

func (p *PGStore) ListUsageRecords(ctx context.Context, workspace, metric string, from, to *time.Time, limit int) ([]RawUsageRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := p.pool.Query(ctx, `SELECT id, cluster, record_id, workspace, workload_kind, workload_name, metric, quantity::text, billed_quantity::text, billing_mode, instance_type, resource_pool, external_labels, window_start, window_end, pulled_at FROM raw_usage_records WHERE ($1='' OR workspace=$1) AND ($2='' OR metric=$2) AND ($3::timestamptz IS NULL OR window_end IS NULL OR window_end >= $3) AND ($4::timestamptz IS NULL OR window_start < $4) ORDER BY window_start DESC LIMIT $5`,
		workspace, metric, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RawUsageRecord
	for rows.Next() {
		var r RawUsageRecord
		var rawExt []byte
		if err := rows.Scan(&r.ID, &r.Cluster, &r.RecordID, &r.Workspace, &r.WorkloadKind, &r.WorkloadName, &r.Metric, &r.Quantity, &r.BilledQuantity, &r.BillingMode, &r.InstanceType, &r.ResourcePool, &rawExt, &r.WindowStart, &r.WindowEnd, &r.PulledAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawExt, &r.ExternalLabels)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGStore) ListBillingCharges(ctx context.Context, workspace string, from, to *time.Time, limit int) ([]BillingCharge, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := p.pool.Query(ctx, `SELECT charge_key, cluster, record_id, workspace, metric, delta_quantity::text, unit_price::text, amount::text, currency, rule_id, wallet_tx_id, charged_at FROM billing_charges WHERE ($1='' OR workspace=$1) AND ($2::timestamptz IS NULL OR charged_at >= $2) AND ($3::timestamptz IS NULL OR charged_at < $3) ORDER BY charged_at DESC LIMIT $4`, workspace, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BillingCharge
	for rows.Next() {
		var c BillingCharge
		if err := rows.Scan(&c.ChargeKey, &c.Cluster, &c.RecordID, &c.Workspace, &c.Metric, &c.DeltaQuantity, &c.UnitPrice, &c.Amount, &c.Currency, &c.RuleID, &c.WalletTxID, &c.ChargedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PGStore) ListPendingSuspensions(ctx context.Context) ([]WorkspaceSuspension, error) {
	rows, err := p.pool.Query(ctx, `SELECT workspace, cluster, suspended, reason, synced, last_error, updated_at FROM workspace_suspensions WHERE synced = FALSE ORDER BY workspace, cluster`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceSuspension
	for rows.Next() {
		var s WorkspaceSuspension
		if err := rows.Scan(&s.Workspace, &s.Cluster, &s.Suspended, &s.Reason, &s.Synced, &s.LastError, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PGStore) ListWorkspaceSuspensions(ctx context.Context, workspace string) ([]WorkspaceSuspension, error) {
	rows, err := p.pool.Query(ctx, `SELECT workspace, cluster, suspended, reason, synced, last_error, updated_at FROM workspace_suspensions WHERE ($1='' OR workspace=$1) ORDER BY workspace, cluster`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceSuspension
	for rows.Next() {
		var s WorkspaceSuspension
		if err := rows.Scan(&s.Workspace, &s.Cluster, &s.Suspended, &s.Reason, &s.Synced, &s.LastError, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PGStore) UpsertWorkspaceSuspension(ctx context.Context, s WorkspaceSuspension) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO workspace_suspensions (workspace, cluster, suspended, reason, synced, last_error, updated_at) VALUES ($1,$2,$3,$4,$5,$6,NOW()) ON CONFLICT (workspace, cluster) DO UPDATE SET suspended=EXCLUDED.suspended, reason=EXCLUDED.reason, synced=EXCLUDED.synced, last_error=EXCLUDED.last_error, updated_at=NOW()`,
		s.Workspace, s.Cluster, s.Suspended, s.Reason, s.Synced, s.LastError)
	return err
}

func (p *PGStore) MarkSuspensionSynced(ctx context.Context, workspace, cluster string, suspended bool) error {
	_, err := p.pool.Exec(ctx, `UPDATE workspace_suspensions SET synced=TRUE, last_error='', updated_at=NOW() WHERE workspace=$1 AND cluster=$2 AND suspended=$3`, workspace, cluster, suspended)
	return err
}

func (p *PGStore) MarkSuspensionError(ctx context.Context, workspace, cluster, errMsg string) error {
	_, err := p.pool.Exec(ctx, `UPDATE workspace_suspensions SET last_error=$3, updated_at=NOW() WHERE workspace=$1 AND cluster=$2`, workspace, cluster, errMsg)
	return err
}
