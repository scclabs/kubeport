-- Copyright 2026 The scclabs Authors.
-- Single PostgreSQL control-plane schema for kp-hub.

CREATE TABLE IF NOT EXISTS workspaces (
    name            TEXT PRIMARY KEY,
    display_name    TEXT NOT NULL DEFAULT '',
    owner_principal TEXT NOT NULL DEFAULT '',
    spec_json       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS workloads (
    id                 TEXT PRIMARY KEY,
    workspace          TEXT NOT NULL,
    cluster            TEXT NOT NULL,
    kind               TEXT NOT NULL,
    name               TEXT NOT NULL,
    desired_generation BIGINT NOT NULL DEFAULT 1,
    synced_generation  BIGINT NOT NULL DEFAULT 0,
    sync_state         TEXT NOT NULL DEFAULT 'Pending',
    observed_phase     TEXT NOT NULL DEFAULT 'Pending',
    spec_json          JSONB NOT NULL DEFAULT '{}'::jsonb,
    status_json        JSONB NOT NULL DEFAULT '{}'::jsonb,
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
    id           TEXT PRIMARY KEY,
    workspace    TEXT NOT NULL,
    cluster      TEXT NOT NULL,
    metric       TEXT NOT NULL,
    quantity     NUMERIC(20, 6) NOT NULL,
    amount       NUMERIC(20, 6) NOT NULL DEFAULT 0,
    currency     TEXT NOT NULL DEFAULT '',
    window_start TIMESTAMPTZ NOT NULL,
    window_end   TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_metering_workspace_window
    ON metering_records (workspace, window_start, window_end);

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
