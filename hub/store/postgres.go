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
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PostgresStore backs Store with a single PostgreSQL database via database/sql.
type PostgresStore struct {
	db *sql.DB
}

// OpenPostgres opens a PostgreSQL connection using the first registered
// PostgreSQL database/sql driver (pgx or postgres) and applies SchemaSQL.
func OpenPostgres(ctx context.Context, dsn string) (*PostgresStore, error) {
	driver := detectPostgresDriver()
	if driver == "" {
		return nil, errors.New("store: no PostgreSQL database/sql driver registered (link pgx/v5/stdlib or lib/pq)")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open postgres: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping postgres: %w", err)
	}
	s := &PostgresStore{db: db}
	if err := s.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// NewPostgres wraps an existing *sql.DB (used by callers with custom pools or tests).
func NewPostgres(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

func detectPostgresDriver() string {
	for _, name := range sql.Drivers() {
		switch name {
		case "pgx", "postgres":
			return name
		}
	}
	return ""
}

// Migrate applies the idempotent SchemaSQL DDL.
func (p *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := p.db.ExecContext(ctx, SchemaSQL); err != nil {
		return fmt.Errorf("store: migrate schema: %w", err)
	}
	return nil
}

func (p *PostgresStore) UpsertWorkspace(ctx context.Context, ws *WorkspaceRecord) error {
	spec := ws.SpecJSON
	if len(spec) == 0 {
		spec = []byte("{}")
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO workspaces (name, display_name, owner_principal, spec_json, updated_at)
		VALUES ($1, $2, $3, $4::jsonb, NOW())
		ON CONFLICT (name) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			owner_principal = EXCLUDED.owner_principal,
			spec_json = EXCLUDED.spec_json,
			updated_at = NOW()`,
		ws.Name, ws.DisplayName, ws.OwnerPrincipal, string(spec))
	return err
}

func (p *PostgresStore) GetWorkspace(ctx context.Context, name string) (*WorkspaceRecord, error) {
	var rec WorkspaceRecord
	var spec []byte
	err := p.db.QueryRowContext(ctx, `
		SELECT name, display_name, owner_principal, spec_json, created_at, updated_at
		FROM workspaces WHERE name = $1`, name).
		Scan(&rec.Name, &rec.DisplayName, &rec.OwnerPrincipal, &spec, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.SpecJSON = spec
	return &rec, nil
}

func (p *PostgresStore) ListWorkspaces(ctx context.Context) ([]WorkspaceRecord, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT name, display_name, owner_principal, spec_json, created_at, updated_at
		FROM workspaces ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]WorkspaceRecord, 0)
	for rows.Next() {
		var rec WorkspaceRecord
		var spec []byte
		if err := rows.Scan(&rec.Name, &rec.DisplayName, &rec.OwnerPrincipal, &spec, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		rec.SpecJSON = spec
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteWorkspace(ctx context.Context, name string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM workspaces WHERE name = $1`, name)
	return err
}

func (p *PostgresStore) UpsertWorkload(ctx context.Context, wl *WorkloadRecord) error {
	id := wl.ID
	if id == "" {
		id = WorkloadID(wl.Workspace, wl.Cluster, wl.Kind, wl.Name)
	}
	spec := wl.SpecJSON
	if len(spec) == 0 {
		spec = []byte("{}")
	}
	status := wl.StatusJSON
	if len(status) == 0 {
		status = []byte("{}")
	}
	syncState := wl.SyncState
	if syncState == "" {
		syncState = SyncPending
	}
	gen := wl.DesiredGeneration
	if gen == 0 {
		gen = 1
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO workloads (
			id, workspace, cluster, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, spec_json, status_json, last_error, terminal_at, deleting, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12,$13,$14,NOW())
		ON CONFLICT (id) DO UPDATE SET
			desired_generation = EXCLUDED.desired_generation,
			synced_generation = EXCLUDED.synced_generation,
			sync_state = EXCLUDED.sync_state,
			observed_phase = EXCLUDED.observed_phase,
			spec_json = EXCLUDED.spec_json,
			status_json = EXCLUDED.status_json,
			last_error = EXCLUDED.last_error,
			terminal_at = EXCLUDED.terminal_at,
			deleting = EXCLUDED.deleting,
			updated_at = NOW()`,
		id, wl.Workspace, wl.Cluster, wl.Kind, wl.Name, gen, wl.SyncedGeneration,
		syncState, wl.ObservedPhase, string(spec), string(status), wl.LastError, wl.TerminalAt, wl.Deleting)
	return err
}

func (p *PostgresStore) GetWorkload(ctx context.Context, id string) (*WorkloadRecord, error) {
	var rec WorkloadRecord
	var spec, status []byte
	var terminal sql.NullTime
	err := p.db.QueryRowContext(ctx, `
		SELECT id, workspace, cluster, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, spec_json, status_json, last_error,
			created_at, updated_at, terminal_at, deleting
		FROM workloads WHERE id = $1`, id).
		Scan(&rec.ID, &rec.Workspace, &rec.Cluster, &rec.Kind, &rec.Name, &rec.DesiredGeneration,
			&rec.SyncedGeneration, &rec.SyncState, &rec.ObservedPhase, &spec, &status,
			&rec.LastError, &rec.CreatedAt, &rec.UpdatedAt, &terminal, &rec.Deleting)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.SpecJSON, rec.StatusJSON = spec, status
	if terminal.Valid {
		t := terminal.Time
		rec.TerminalAt = &t
	}
	return &rec, nil
}

func (p *PostgresStore) ListWorkloads(ctx context.Context, f *WorkloadFilter) (WorkloadPage, error) {
	if f == nil {
		f = &WorkloadFilter{}
	}
	var where []string
	var args []any
	add := func(col, val string) {
		if val != "" {
			args = append(args, val)
			where = append(where, fmt.Sprintf("%s = $%d", col, len(args)))
		}
	}
	add("workspace", f.Workspace)
	add("cluster", f.Cluster)
	add("kind", f.Kind)
	add("observed_phase", f.Phase)

	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM workloads"+clause, args...).Scan(&total); err != nil {
		return WorkloadPage{}, err
	}

	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 500 {
		pageSize = 500
	}
	offset := decodeOffset(f.PageToken)
	args = append(args, pageSize, offset)
	query := fmt.Sprintf(`
		SELECT id, workspace, cluster, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, spec_json, status_json, last_error,
			created_at, updated_at, terminal_at, deleting
		FROM workloads%s
		ORDER BY created_at DESC, id ASC
		LIMIT $%d OFFSET $%d`, clause, len(args)-1, len(args))

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return WorkloadPage{}, err
	}
	defer func() { _ = rows.Close() }()
	items, err := scanWorkloads(rows)
	if err != nil {
		return WorkloadPage{}, err
	}
	page := WorkloadPage{Items: items, TotalSize: total}
	if offset+len(items) < total {
		page.NextPageToken = encodeOffset(offset + len(items))
	}
	return page, nil
}

func (p *PostgresStore) DeleteWorkload(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM workloads WHERE id = $1`, id)
	return err
}

func (p *PostgresStore) ListPendingSync(ctx context.Context, limit int) ([]WorkloadRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, workspace, cluster, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, spec_json, status_json, last_error,
			created_at, updated_at, terminal_at, deleting
		FROM workloads
		WHERE (sync_state IN ('Pending', 'Error') OR deleting = TRUE OR synced_generation < desired_generation)
		  AND (sync_state <> 'Archived' OR deleting = TRUE)
		ORDER BY updated_at ASC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanWorkloads(rows)
}

func (p *PostgresStore) ListTerminalBefore(ctx context.Context, cutoff time.Time, limit int) ([]WorkloadRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, workspace, cluster, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, spec_json, status_json, last_error,
			created_at, updated_at, terminal_at, deleting
		FROM workloads
		WHERE sync_state = 'Synced' AND deleting = FALSE AND terminal_at IS NOT NULL AND terminal_at <= $1
		ORDER BY terminal_at ASC
		LIMIT $2`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanWorkloads(rows)
}

func (p *PostgresStore) UpsertMeteringRecord(ctx context.Context, rec *MeteringRecord) error {
	amount := rec.Amount
	if amount == "" {
		amount = "0"
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO metering_records (
			id, workspace, cluster, metric, quantity, amount, currency, window_start, window_end
		) VALUES ($1,$2,$3,$4,$5::numeric,$6::numeric,$7,$8,$9)
		ON CONFLICT (id) DO UPDATE SET
			quantity = EXCLUDED.quantity,
			amount = EXCLUDED.amount,
			currency = EXCLUDED.currency,
			window_end = EXCLUDED.window_end`,
		rec.ID, rec.Workspace, rec.Cluster, rec.Metric, rec.Quantity, amount, rec.Currency, rec.WindowStart, rec.WindowEnd)
	return err
}

func (p *PostgresStore) QueryMetering(ctx context.Context, workspace string, from, to *time.Time) ([]MeteringRecord, error) {
	var where []string
	var args []any
	if workspace != "" {
		args = append(args, workspace)
		where = append(where, fmt.Sprintf("workspace = $%d", len(args)))
	}
	if to != nil {
		args = append(args, *to)
		where = append(where, fmt.Sprintf("window_start <= $%d", len(args)))
	}
	if from != nil {
		args = append(args, *from)
		where = append(where, fmt.Sprintf("window_end >= $%d", len(args)))
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, workspace, cluster, metric, quantity::text, amount::text, currency, window_start, window_end, created_at
		FROM metering_records`+clause+` ORDER BY window_start ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]MeteringRecord, 0)
	for rows.Next() {
		var rec MeteringRecord
		if err := rows.Scan(&rec.ID, &rec.Workspace, &rec.Cluster, &rec.Metric, &rec.Quantity,
			&rec.Amount, &rec.Currency, &rec.WindowStart, &rec.WindowEnd, &rec.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) GetIdempotency(ctx context.Context, scope, key string, now time.Time) (*IdempotencyRecord, error) {
	var rec IdempotencyRecord
	err := p.db.QueryRowContext(ctx, `
		SELECT scope, key, request_hash, status_code, response_body, expires_at
		FROM idempotency_keys
		WHERE scope = $1 AND key = $2 AND expires_at > $3`, scope, key, now).
		Scan(&rec.Scope, &rec.Key, &rec.RequestHash, &rec.StatusCode, &rec.ResponseBody, &rec.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (p *PostgresStore) SaveIdempotency(ctx context.Context, rec *IdempotencyRecord) error {
	_, _ = p.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= NOW()`)
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO idempotency_keys (scope, key, request_hash, status_code, response_body, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (scope, key) DO UPDATE SET
			request_hash = EXCLUDED.request_hash,
			status_code = EXCLUDED.status_code,
			response_body = EXCLUDED.response_body,
			expires_at = EXCLUDED.expires_at`,
		rec.Scope, rec.Key, rec.RequestHash, rec.StatusCode, rec.ResponseBody, rec.ExpiresAt)
	return err
}

func (p *PostgresStore) Close() error { return p.db.Close() }

func scanWorkloads(rows *sql.Rows) ([]WorkloadRecord, error) {
	out := make([]WorkloadRecord, 0)
	for rows.Next() {
		var rec WorkloadRecord
		var spec, status []byte
		var terminal sql.NullTime
		if err := rows.Scan(&rec.ID, &rec.Workspace, &rec.Cluster, &rec.Kind, &rec.Name,
			&rec.DesiredGeneration, &rec.SyncedGeneration, &rec.SyncState, &rec.ObservedPhase,
			&spec, &status, &rec.LastError, &rec.CreatedAt, &rec.UpdatedAt, &terminal, &rec.Deleting); err != nil {
			return nil, err
		}
		rec.SpecJSON, rec.StatusJSON = spec, status
		if terminal.Valid {
			t := terminal.Time
			rec.TerminalAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
