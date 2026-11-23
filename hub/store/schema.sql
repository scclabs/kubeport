-- Copyright 2026 The scclabs Authors.
-- Single PostgreSQL control-plane schema for kp-hub.
-- Supports both private deployments (tenants, users, spec pricing & usage
-- statistics) and public-cloud Layer 3 API integration (workspaces, queues,
-- workloads, raw physical metering outbox, and 24-hour idempotency keys).

CREATE TABLE IF NOT EXISTS tenants (
    id                     TEXT PRIMARY KEY,
    slug                   TEXT NOT NULL UNIQUE,
    display_name           TEXT NOT NULL DEFAULT '',
    admins                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_resource_pools JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_storage_pools  JSONB NOT NULL DEFAULT '[]'::jsonb,
    quota                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    status                 TEXT NOT NULL DEFAULT 'ACTIVE',
    suspend_reason         TEXT NOT NULL DEFAULT '',
    external_labels        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tenants_status
    ON tenants (status);

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL DEFAULT 'user',
    tenant_id     TEXT NOT NULL DEFAULT '',
    workspaces    JSONB NOT NULL DEFAULT '[]'::jsonb,
    clusters      JSONB NOT NULL DEFAULT '[]'::jsonb,
    groups        JSONB NOT NULL DEFAULT '[]'::jsonb,
    password_hash TEXT NOT NULL DEFAULT '',
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_users_tenant
    ON users (tenant_id)
    WHERE tenant_id <> '';

CREATE INDEX IF NOT EXISTS idx_users_role
    ON users (role);

CREATE TABLE IF NOT EXISTS spec_prices (
    id            TEXT PRIMARY KEY,
    instance_type TEXT NOT NULL,
    resource_pool TEXT NOT NULL DEFAULT '',
    metric        TEXT NOT NULL,
    unit_price    NUMERIC(20, 6) NOT NULL,
    currency      TEXT NOT NULL DEFAULT 'CNY',
    description   TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (instance_type, resource_pool, metric)
);

CREATE INDEX IF NOT EXISTS idx_spec_prices_lookup
    ON spec_prices (metric, instance_type, resource_pool);

CREATE TABLE IF NOT EXISTS workspaces (
    name            TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL DEFAULT '',
    display_name    TEXT NOT NULL DEFAULT '',
    owner_principal TEXT NOT NULL DEFAULT '',
    spec_json       JSONB NOT NULL DEFAULT '{}'::jsonb,
    external_labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_workspaces_tenant
    ON workspaces (tenant_id)
    WHERE tenant_id <> '';

CREATE TABLE IF NOT EXISTS queues (
    id              TEXT PRIMARY KEY,
    workspace       TEXT NOT NULL,
    name            TEXT NOT NULL,
    cluster         TEXT NOT NULL,
    resource_pool   TEXT NOT NULL DEFAULT '',
    guaranteed_gpus INTEGER NOT NULL DEFAULT 0,
    burst_gpus      INTEGER NOT NULL DEFAULT 0,
    priority_class  TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace, name)
);

CREATE INDEX IF NOT EXISTS idx_queues_workspace
    ON queues (workspace, cluster);

CREATE TABLE IF NOT EXISTS workloads (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL DEFAULT '',
    workspace          TEXT NOT NULL,
    cluster            TEXT NOT NULL,
    queue_id           TEXT NOT NULL DEFAULT '',
    kind               TEXT NOT NULL,
    name               TEXT NOT NULL,
    desired_generation BIGINT NOT NULL DEFAULT 1,
    synced_generation  BIGINT NOT NULL DEFAULT 0,
    sync_state         TEXT NOT NULL DEFAULT 'Pending',
    observed_phase     TEXT NOT NULL DEFAULT 'Pending',
    diagnosis_code     TEXT NOT NULL DEFAULT '',
    spec_json          JSONB NOT NULL DEFAULT '{}'::jsonb,
    status_json        JSONB NOT NULL DEFAULT '{}'::jsonb,
    external_labels    JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_error         TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    terminal_at        TIMESTAMPTZ,
    deleting           BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (workspace, cluster, kind, name)
);

CREATE INDEX IF NOT EXISTS idx_workloads_pending_sync
    ON workloads (updated_at)
    WHERE sync_state IN ('Pending', 'Error') OR deleting = TRUE OR synced_generation < desired_generation;

CREATE INDEX IF NOT EXISTS idx_workloads_terminal_gc
    ON workloads (terminal_at)
    WHERE terminal_at IS NOT NULL AND sync_state = 'Synced';

CREATE INDEX IF NOT EXISTS idx_workloads_workspace_kind
    ON workloads (workspace, kind, created_at DESC);

CREATE TABLE IF NOT EXISTS metering_records (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL DEFAULT '',
    workspace       TEXT NOT NULL,
    cluster         TEXT NOT NULL,
    workload_uid    TEXT NOT NULL DEFAULT '',
    workload_kind   TEXT NOT NULL DEFAULT '',
    instance_type   TEXT NOT NULL DEFAULT '',
    resource_type   TEXT NOT NULL DEFAULT '',
    metric          TEXT NOT NULL,
    quantity        NUMERIC(20, 6) NOT NULL,
    usage_seconds   BIGINT NOT NULL DEFAULT 0,
    external_labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    window_start    TIMESTAMPTZ NOT NULL,
    window_end      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_metering_workspace_window
    ON metering_records (workspace, window_start, window_end);

CREATE INDEX IF NOT EXISTS idx_metering_tenant_cursor
    ON metering_records (tenant_id, created_at ASC, id ASC);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    scope          TEXT NOT NULL,
    key            TEXT NOT NULL,
    request_hash   TEXT NOT NULL,
    status_code    INTEGER NOT NULL,
    response_body  BYTEA NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scope, key)
);

CREATE INDEX IF NOT EXISTS idx_idempotency_expires_at
    ON idempotency_keys (expires_at);
