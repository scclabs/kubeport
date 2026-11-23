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

// ---- Tenants ----------------------------------------------------------------

func (p *PostgresStore) UpsertTenant(ctx context.Context, tenant *TenantRecord) error {
	id := tenant.ID
	slug := tenant.Slug
	if id == "" {
		id = slug
	}
	if slug == "" {
		slug = id
	}
	status := tenant.Status
	if status == "" {
		status = TenantStatusActive
	}
	quota := tenant.Quota
	if len(quota) == 0 {
		quota = []byte("{}")
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO tenants (
			id, slug, display_name, admins, allowed_resource_pools, allowed_storage_pools,
			quota, status, suspend_reason, external_labels, updated_at
		) VALUES ($1,$2,$3,$4::jsonb,$5::jsonb,$6::jsonb,$7::jsonb,$8,$9,$10::jsonb,NOW())
		ON CONFLICT (id) DO UPDATE SET
			slug = EXCLUDED.slug,
			display_name = EXCLUDED.display_name,
			admins = EXCLUDED.admins,
			allowed_resource_pools = EXCLUDED.allowed_resource_pools,
			allowed_storage_pools = EXCLUDED.allowed_storage_pools,
			quota = EXCLUDED.quota,
			status = EXCLUDED.status,
			suspend_reason = EXCLUDED.suspend_reason,
			external_labels = EXCLUDED.external_labels,
			updated_at = NOW()`,
		id, slug, tenant.DisplayName,
		marshalStringsJSON(tenant.Admins),
		marshalStringsJSON(tenant.AllowedResourcePools),
		marshalStringsJSON(tenant.AllowedStoragePools),
		string(quota), status, tenant.SuspendReason, marshalLabelsJSON(tenant.ExternalLabels))
	return err
}

func (p *PostgresStore) GetTenant(ctx context.Context, idOrSlug string) (*TenantRecord, error) {
	var rec TenantRecord
	var admins, rpools, spools, quota, labels []byte
	err := p.db.QueryRowContext(ctx, `
		SELECT id, slug, display_name, admins, allowed_resource_pools, allowed_storage_pools,
			quota, status, suspend_reason, external_labels, created_at, updated_at
		FROM tenants WHERE id = $1 OR slug = $1 LIMIT 1`, idOrSlug).
		Scan(&rec.ID, &rec.Slug, &rec.DisplayName, &admins, &rpools, &spools,
			&quota, &rec.Status, &rec.SuspendReason, &labels, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Admins = unmarshalStringsJSON(admins)
	rec.AllowedResourcePools = unmarshalStringsJSON(rpools)
	rec.AllowedStoragePools = unmarshalStringsJSON(spools)
	rec.Quota = quota
	rec.ExternalLabels = unmarshalLabelsJSON(labels)
	return &rec, nil
}

func (p *PostgresStore) ListTenants(ctx context.Context, f *TenantFilter) ([]TenantRecord, error) {
	if f == nil {
		f = &TenantFilter{}
	}
	var where []string
	var args []any
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, slug, display_name, admins, allowed_resource_pools, allowed_storage_pools,
			quota, status, suspend_reason, external_labels, created_at, updated_at
		FROM tenants`+clause+` ORDER BY created_at ASC, id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]TenantRecord, 0)
	for rows.Next() {
		var rec TenantRecord
		var admins, rpools, spools, quota, labels []byte
		if err := rows.Scan(&rec.ID, &rec.Slug, &rec.DisplayName, &admins, &rpools, &spools,
			&quota, &rec.Status, &rec.SuspendReason, &labels, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		rec.Admins = unmarshalStringsJSON(admins)
		rec.AllowedResourcePools = unmarshalStringsJSON(rpools)
		rec.AllowedStoragePools = unmarshalStringsJSON(spools)
		rec.Quota = quota
		rec.ExternalLabels = unmarshalLabelsJSON(labels)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteTenant(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM tenants WHERE id = $1 OR slug = $1`, id)
	return err
}

// ---- Users ------------------------------------------------------------------

func (p *PostgresStore) UpsertUser(ctx context.Context, user *UserRecord) error {
	username := strings.ToLower(strings.TrimSpace(user.Username))
	id := strings.ToLower(strings.TrimSpace(user.ID))
	if id == "" {
		id = username
	}
	if username == "" {
		username = id
	}
	role := user.Role
	if role == "" {
		role = UserRoleUser
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO users (
			id, username, display_name, email, role, tenant_id,
			workspaces, clusters, groups, password_hash, disabled, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb,$9::jsonb,$10,$11,NOW())
		ON CONFLICT (id) DO UPDATE SET
			username = EXCLUDED.username,
			display_name = EXCLUDED.display_name,
			email = EXCLUDED.email,
			role = EXCLUDED.role,
			tenant_id = EXCLUDED.tenant_id,
			workspaces = EXCLUDED.workspaces,
			clusters = EXCLUDED.clusters,
			groups = EXCLUDED.groups,
			password_hash = CASE WHEN EXCLUDED.password_hash <> '' THEN EXCLUDED.password_hash ELSE users.password_hash END,
			disabled = EXCLUDED.disabled,
			updated_at = NOW()`,
		id, username, user.DisplayName, user.Email, role, user.TenantID,
		marshalStringsJSON(user.Workspaces),
		marshalStringsJSON(user.Clusters),
		marshalStringsJSON(user.Groups),
		user.PasswordHash, user.Disabled)
	return err
}

func (p *PostgresStore) GetUser(ctx context.Context, idOrUsername string) (*UserRecord, error) {
	norm := strings.ToLower(strings.TrimSpace(idOrUsername))
	var rec UserRecord
	var ws, clusters, groups []byte
	err := p.db.QueryRowContext(ctx, `
		SELECT id, username, display_name, email, role, tenant_id,
			workspaces, clusters, groups, password_hash, disabled, created_at, updated_at
		FROM users WHERE id = $1 OR username = $1 LIMIT 1`, norm).
		Scan(&rec.ID, &rec.Username, &rec.DisplayName, &rec.Email, &rec.Role, &rec.TenantID,
			&ws, &clusters, &groups, &rec.PasswordHash, &rec.Disabled, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Workspaces = unmarshalStringsJSON(ws)
	rec.Clusters = unmarshalStringsJSON(clusters)
	rec.Groups = unmarshalStringsJSON(groups)
	return &rec, nil
}

func (p *PostgresStore) ListUsers(ctx context.Context, f *UserFilter) ([]UserRecord, error) {
	if f == nil {
		f = &UserFilter{}
	}
	var where []string
	var args []any
	add := func(col string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if f.TenantID != "" {
		add("tenant_id", f.TenantID)
	}
	if f.Role != "" {
		add("role", f.Role)
	}
	if f.Disabled != nil {
		add("disabled", *f.Disabled)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, username, display_name, email, role, tenant_id,
			workspaces, clusters, groups, password_hash, disabled, created_at, updated_at
		FROM users`+clause+` ORDER BY username ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]UserRecord, 0)
	for rows.Next() {
		var rec UserRecord
		var ws, clusters, groups []byte
		if err := rows.Scan(&rec.ID, &rec.Username, &rec.DisplayName, &rec.Email, &rec.Role, &rec.TenantID,
			&ws, &clusters, &groups, &rec.PasswordHash, &rec.Disabled, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		rec.Workspaces = unmarshalStringsJSON(ws)
		rec.Clusters = unmarshalStringsJSON(clusters)
		rec.Groups = unmarshalStringsJSON(groups)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteUser(ctx context.Context, idOrUsername string) error {
	norm := strings.ToLower(strings.TrimSpace(idOrUsername))
	_, err := p.db.ExecContext(ctx, `DELETE FROM users WHERE id = $1 OR username = $1`, norm)
	return err
}

// ---- Spec Prices ------------------------------------------------------------

func (p *PostgresStore) UpsertSpecPrice(ctx context.Context, price *SpecPriceRecord) error {
	it := strings.TrimSpace(price.InstanceType)
	if it == "" {
		it = "*"
	}
	rp := strings.TrimSpace(price.ResourcePool)
	metric := strings.TrimSpace(price.Metric)
	currency := price.Currency
	if currency == "" {
		currency = "CNY"
	}
	id := price.ID
	if id == "" {
		id = SpecPriceID(it, rp, metric)
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO spec_prices (
			id, instance_type, resource_pool, metric, unit_price, currency, description, updated_at
		) VALUES ($1,$2,$3,$4,$5::numeric,$6,$7,NOW())
		ON CONFLICT (id) DO UPDATE SET
			instance_type = EXCLUDED.instance_type,
			resource_pool = EXCLUDED.resource_pool,
			metric = EXCLUDED.metric,
			unit_price = EXCLUDED.unit_price,
			currency = EXCLUDED.currency,
			description = EXCLUDED.description,
			updated_at = NOW()`,
		id, it, rp, metric, price.UnitPrice, currency, price.Description)
	return err
}

func (p *PostgresStore) GetSpecPrice(ctx context.Context, id string) (*SpecPriceRecord, error) {
	var rec SpecPriceRecord
	err := p.db.QueryRowContext(ctx, `
		SELECT id, instance_type, resource_pool, metric, unit_price::text, currency, description, created_at, updated_at
		FROM spec_prices WHERE id = $1`, id).
		Scan(&rec.ID, &rec.InstanceType, &rec.ResourcePool, &rec.Metric, &rec.UnitPrice,
			&rec.Currency, &rec.Description, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (p *PostgresStore) ListSpecPrices(ctx context.Context, f *SpecPriceFilter) ([]SpecPriceRecord, error) {
	if f == nil {
		f = &SpecPriceFilter{}
	}
	var where []string
	var args []any
	addEq := func(col, val string) {
		if val != "" {
			args = append(args, val)
			where = append(where, fmt.Sprintf("%s = $%d", col, len(args)))
		}
	}
	addEq("instance_type", f.InstanceType)
	addEq("resource_pool", f.ResourcePool)
	addEq("metric", f.Metric)
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, instance_type, resource_pool, metric, unit_price::text, currency, description, created_at, updated_at
		FROM spec_prices`+clause+` ORDER BY instance_type ASC, resource_pool ASC, metric ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SpecPriceRecord, 0)
	for rows.Next() {
		var rec SpecPriceRecord
		if err := rows.Scan(&rec.ID, &rec.InstanceType, &rec.ResourcePool, &rec.Metric, &rec.UnitPrice,
			&rec.Currency, &rec.Description, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteSpecPrice(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM spec_prices WHERE id = $1`, id)
	return err
}

// ---- Workspaces -------------------------------------------------------------

func (p *PostgresStore) UpsertWorkspace(ctx context.Context, ws *WorkspaceRecord) error {
	spec := ws.SpecJSON
	if len(spec) == 0 {
		spec = []byte("{}")
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO workspaces (name, tenant_id, display_name, owner_principal, spec_json, external_labels, updated_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, NOW())
		ON CONFLICT (name) DO UPDATE SET
			tenant_id = EXCLUDED.tenant_id,
			display_name = EXCLUDED.display_name,
			owner_principal = EXCLUDED.owner_principal,
			spec_json = EXCLUDED.spec_json,
			external_labels = EXCLUDED.external_labels,
			updated_at = NOW()`,
		ws.Name, ws.TenantID, ws.DisplayName, ws.OwnerPrincipal, string(spec), marshalLabelsJSON(ws.ExternalLabels))
	return err
}

func (p *PostgresStore) GetWorkspace(ctx context.Context, name string) (*WorkspaceRecord, error) {
	var rec WorkspaceRecord
	var spec, labels []byte
	err := p.db.QueryRowContext(ctx, `
		SELECT name, tenant_id, display_name, owner_principal, spec_json, external_labels, created_at, updated_at
		FROM workspaces WHERE name = $1`, name).
		Scan(&rec.Name, &rec.TenantID, &rec.DisplayName, &rec.OwnerPrincipal, &spec, &labels, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.SpecJSON = spec
	rec.ExternalLabels = unmarshalLabelsJSON(labels)
	return &rec, nil
}

func (p *PostgresStore) ListWorkspaces(ctx context.Context) ([]WorkspaceRecord, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT name, tenant_id, display_name, owner_principal, spec_json, external_labels, created_at, updated_at
		FROM workspaces ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]WorkspaceRecord, 0)
	for rows.Next() {
		var rec WorkspaceRecord
		var spec, labels []byte
		if err := rows.Scan(&rec.Name, &rec.TenantID, &rec.DisplayName, &rec.OwnerPrincipal, &spec, &labels, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		rec.SpecJSON = spec
		rec.ExternalLabels = unmarshalLabelsJSON(labels)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteWorkspace(ctx context.Context, name string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM workspaces WHERE name = $1`, name)
	return err
}

// ---- Queues -----------------------------------------------------------------

func (p *PostgresStore) UpsertQueue(ctx context.Context, q *QueueRecord) error {
	id := q.ID
	if id == "" {
		id = QueueID(q.Workspace, q.Name)
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO queues (
			id, workspace, name, cluster, resource_pool, guaranteed_gpus, burst_gpus, priority_class, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW())
		ON CONFLICT (workspace, name) DO UPDATE SET
			cluster = EXCLUDED.cluster,
			resource_pool = EXCLUDED.resource_pool,
			guaranteed_gpus = EXCLUDED.guaranteed_gpus,
			burst_gpus = EXCLUDED.burst_gpus,
			priority_class = EXCLUDED.priority_class,
			updated_at = NOW()`,
		id, q.Workspace, q.Name, q.Cluster, q.ResourcePool, q.GuaranteedGPUs, q.BurstGPUs, q.PriorityClass)
	return err
}

func (p *PostgresStore) GetQueue(ctx context.Context, workspace, name string) (*QueueRecord, error) {
	var rec QueueRecord
	err := p.db.QueryRowContext(ctx, `
		SELECT id, workspace, name, cluster, resource_pool, guaranteed_gpus, burst_gpus, priority_class, created_at, updated_at
		FROM queues WHERE workspace = $1 AND name = $2`, workspace, name).
		Scan(&rec.ID, &rec.Workspace, &rec.Name, &rec.Cluster, &rec.ResourcePool,
			&rec.GuaranteedGPUs, &rec.BurstGPUs, &rec.PriorityClass, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (p *PostgresStore) ListQueues(ctx context.Context, workspace string) ([]QueueRecord, error) {
	query := `
		SELECT id, workspace, name, cluster, resource_pool, guaranteed_gpus, burst_gpus, priority_class, created_at, updated_at
		FROM queues`
	var args []any
	if workspace != "" {
		query += ` WHERE workspace = $1`
		args = append(args, workspace)
	}
	query += ` ORDER BY workspace ASC, name ASC`
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]QueueRecord, 0)
	for rows.Next() {
		var rec QueueRecord
		if err := rows.Scan(&rec.ID, &rec.Workspace, &rec.Name, &rec.Cluster, &rec.ResourcePool,
			&rec.GuaranteedGPUs, &rec.BurstGPUs, &rec.PriorityClass, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DeleteQueue(ctx context.Context, workspace, name string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM queues WHERE workspace = $1 AND name = $2`, workspace, name)
	return err
}

// ---- Workloads --------------------------------------------------------------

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
			id, tenant_id, workspace, cluster, queue_id, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, diagnosis_code, spec_json, status_json, external_labels, last_error, terminal_at, deleting, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14::jsonb,$15::jsonb,$16,$17,$18,NOW())
		ON CONFLICT (id) DO UPDATE SET
			tenant_id = EXCLUDED.tenant_id,
			queue_id = EXCLUDED.queue_id,
			desired_generation = EXCLUDED.desired_generation,
			synced_generation = EXCLUDED.synced_generation,
			sync_state = EXCLUDED.sync_state,
			observed_phase = EXCLUDED.observed_phase,
			diagnosis_code = EXCLUDED.diagnosis_code,
			spec_json = EXCLUDED.spec_json,
			status_json = EXCLUDED.status_json,
			external_labels = EXCLUDED.external_labels,
			last_error = EXCLUDED.last_error,
			terminal_at = EXCLUDED.terminal_at,
			deleting = EXCLUDED.deleting,
			updated_at = NOW()`,
		id, wl.TenantID, wl.Workspace, wl.Cluster, wl.QueueID, wl.Kind, wl.Name, gen, wl.SyncedGeneration,
		syncState, wl.ObservedPhase, wl.DiagnosisCode, string(spec), string(status), marshalLabelsJSON(wl.ExternalLabels),
		wl.LastError, wl.TerminalAt, wl.Deleting)
	return err
}

func (p *PostgresStore) GetWorkload(ctx context.Context, id string) (*WorkloadRecord, error) {
	var rec WorkloadRecord
	var spec, status, labels []byte
	var terminal sql.NullTime
	err := p.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace, cluster, queue_id, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, diagnosis_code, spec_json, status_json, external_labels, last_error,
			created_at, updated_at, terminal_at, deleting
		FROM workloads WHERE id = $1`, id).
		Scan(&rec.ID, &rec.TenantID, &rec.Workspace, &rec.Cluster, &rec.QueueID, &rec.Kind, &rec.Name,
			&rec.DesiredGeneration, &rec.SyncedGeneration, &rec.SyncState, &rec.ObservedPhase, &rec.DiagnosisCode,
			&spec, &status, &labels, &rec.LastError, &rec.CreatedAt, &rec.UpdatedAt, &terminal, &rec.Deleting)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.SpecJSON, rec.StatusJSON = spec, status
	rec.ExternalLabels = unmarshalLabelsJSON(labels)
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
	add("tenant_id", f.TenantID)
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
		SELECT id, tenant_id, workspace, cluster, queue_id, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, diagnosis_code, spec_json, status_json, external_labels, last_error,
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
		SELECT id, tenant_id, workspace, cluster, queue_id, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, diagnosis_code, spec_json, status_json, external_labels, last_error,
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
		SELECT id, tenant_id, workspace, cluster, queue_id, kind, name, desired_generation, synced_generation,
			sync_state, observed_phase, diagnosis_code, spec_json, status_json, external_labels, last_error,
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

// ---- Metering ---------------------------------------------------------------

func (p *PostgresStore) UpsertMeteringRecord(ctx context.Context, rec *MeteringRecord) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO metering_records (
			id, tenant_id, workspace, cluster, workload_uid, workload_kind,
			instance_type, resource_type, metric, quantity, usage_seconds, external_labels, window_start, window_end
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::numeric,$11,$12::jsonb,$13,$14)
		ON CONFLICT (id) DO UPDATE SET
			tenant_id = EXCLUDED.tenant_id,
			workload_uid = EXCLUDED.workload_uid,
			workload_kind = EXCLUDED.workload_kind,
			instance_type = EXCLUDED.instance_type,
			resource_type = EXCLUDED.resource_type,
			quantity = EXCLUDED.quantity,
			usage_seconds = EXCLUDED.usage_seconds,
			external_labels = EXCLUDED.external_labels,
			window_end = EXCLUDED.window_end`,
		rec.ID, rec.TenantID, rec.Workspace, rec.Cluster,
		rec.WorkloadUID, rec.WorkloadKind, rec.InstanceType, rec.ResourceType, rec.Metric, rec.Quantity,
		rec.UsageSeconds, marshalLabelsJSON(rec.ExternalLabels), rec.WindowStart, rec.WindowEnd)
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
		SELECT id, tenant_id, workspace, cluster, workload_uid, workload_kind,
			instance_type, resource_type, metric, quantity::text, usage_seconds, external_labels, window_start, window_end, created_at
		FROM metering_records`+clause+` ORDER BY window_start ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanMetering(rows)
}

func (p *PostgresStore) ListMeteringRecords(ctx context.Context, f *MeteringFilter) (MeteringPage, error) {
	if f == nil {
		f = &MeteringFilter{}
	}
	var where []string
	var args []any
	addEq := func(col, val string) {
		if val != "" {
			args = append(args, val)
			where = append(where, fmt.Sprintf("%s = $%d", col, len(args)))
		}
	}
	addEq("tenant_id", f.TenantID)
	addEq("workspace", f.Workspace)
	addEq("cluster", f.Cluster)
	addEq("metric", f.Metric)
	if f.To != nil {
		args = append(args, *f.To)
		where = append(where, fmt.Sprintf("window_start <= $%d", len(args)))
	}
	if f.From != nil {
		args = append(args, *f.From)
		where = append(where, fmt.Sprintf("window_end >= $%d", len(args)))
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := p.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM metering_records"+clause, args...).Scan(&total); err != nil {
		return MeteringPage{}, err
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > 1000 {
		pageSize = 1000
	}
	offset := decodeOffset(f.PageToken)
	args = append(args, pageSize, offset)
	query := fmt.Sprintf(`
		SELECT id, tenant_id, workspace, cluster, workload_uid, workload_kind,
			instance_type, resource_type, metric, quantity::text, usage_seconds, external_labels, window_start, window_end, created_at
		FROM metering_records%s
		ORDER BY created_at ASC, id ASC
		LIMIT $%d OFFSET $%d`, clause, len(args)-1, len(args))
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return MeteringPage{}, err
	}
	defer func() { _ = rows.Close() }()
	items, err := scanMetering(rows)
	if err != nil {
		return MeteringPage{}, err
	}
	page := MeteringPage{Items: items, TotalSize: total}
	if offset+len(items) < total {
		page.NextPageToken = encodeOffset(offset + len(items))
	}
	return page, nil
}

// ---- Idempotency ------------------------------------------------------------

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
		var spec, status, labels []byte
		var terminal sql.NullTime
		if err := rows.Scan(&rec.ID, &rec.TenantID, &rec.Workspace, &rec.Cluster, &rec.QueueID, &rec.Kind, &rec.Name,
			&rec.DesiredGeneration, &rec.SyncedGeneration, &rec.SyncState, &rec.ObservedPhase, &rec.DiagnosisCode,
			&spec, &status, &labels, &rec.LastError, &rec.CreatedAt, &rec.UpdatedAt, &terminal, &rec.Deleting); err != nil {
			return nil, err
		}
		rec.SpecJSON, rec.StatusJSON = spec, status
		rec.ExternalLabels = unmarshalLabelsJSON(labels)
		if terminal.Valid {
			t := terminal.Time
			rec.TerminalAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanMetering(rows *sql.Rows) ([]MeteringRecord, error) {
	out := make([]MeteringRecord, 0)
	for rows.Next() {
		var rec MeteringRecord
		var labels []byte
		if err := rows.Scan(&rec.ID, &rec.TenantID, &rec.Workspace, &rec.Cluster,
			&rec.WorkloadUID, &rec.WorkloadKind, &rec.InstanceType, &rec.ResourceType, &rec.Metric, &rec.Quantity,
			&rec.UsageSeconds, &labels, &rec.WindowStart, &rec.WindowEnd, &rec.CreatedAt); err != nil {
			return nil, err
		}
		rec.ExternalLabels = unmarshalLabelsJSON(labels)
		out = append(out, rec)
	}
	return out, rows.Err()
}
