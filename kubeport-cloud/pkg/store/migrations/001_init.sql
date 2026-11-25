-- kubeport-cloud PostgreSQL schema (001_init.sql)

CREATE TABLE IF NOT EXISTS clusters (
    name TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    api_url TEXT NOT NULL,
    region TEXT NOT NULL DEFAULT '',
    ca_pem TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS users (
    username TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    email TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'user',
    workspaces_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    groups_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    password_hash TEXT NOT NULL DEFAULT '',
    disabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS api_keys (
    key_id TEXT PRIMARY KEY,
    username TEXT NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    prefix TEXT NOT NULL DEFAULT '',
    token_hash TEXT UNIQUE NOT NULL,
    role TEXT NOT NULL DEFAULT 'user',
    workspaces_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    revoked BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS wallets (
    id TEXT PRIMARY KEY,
    workspace TEXT NOT NULL,
    owner TEXT NOT NULL DEFAULT '',
    currency TEXT NOT NULL DEFAULT 'CNY',
    balance NUMERIC(18,4) NOT NULL DEFAULT 0,
    low_balance_threshold NUMERIC(18,4),
    purchase_limit NUMERIC(18,4),
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace, owner)
);

CREATE TABLE IF NOT EXISTS wallet_transactions (
    id TEXT PRIMARY KEY,
    entry_id TEXT UNIQUE NOT NULL,
    wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
    workspace TEXT NOT NULL,
    owner TEXT NOT NULL DEFAULT '',
    tx_type TEXT NOT NULL,
    amount NUMERIC(18,4) NOT NULL,
    currency TEXT NOT NULL,
    balance_before NUMERIC(18,4) NOT NULL,
    balance_after NUMERIC(18,4) NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    operator TEXT NOT NULL DEFAULT '',
    order_ref TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_wallet_tx_ws_created ON wallet_transactions (workspace, created_at DESC);

CREATE TABLE IF NOT EXISTS pricing_rules (
    id TEXT PRIMARY KEY,
    metric TEXT NOT NULL,
    cluster TEXT NOT NULL DEFAULT '',
    resource_pool TEXT NOT NULL DEFAULT '',
    instance_type TEXT NOT NULL DEFAULT '',
    billing_mode TEXT NOT NULL DEFAULT '',
    unit_price NUMERIC(18,6) NOT NULL,
    currency TEXT NOT NULL DEFAULT 'CNY',
    description TEXT NOT NULL DEFAULT '',
    effective_from TIMESTAMPTZ,
    effective_to TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS pool_orders (
    id TEXT PRIMARY KEY,
    workspace TEXT NOT NULL,
    cluster TEXT NOT NULL,
    pool_name TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT 'Dedicated',
    instance_type TEXT NOT NULL,
    node_count INTEGER NOT NULL,
    duration_days INTEGER NOT NULL,
    payer TEXT NOT NULL DEFAULT 'workspace',
    payer_name TEXT NOT NULL DEFAULT '',
    wallet_id TEXT NOT NULL,
    currency TEXT NOT NULL,
    unit_price NUMERIC(18,6) NOT NULL,
    total_price NUMERIC(18,4) NOT NULL,
    charged_amount NUMERIC(18,4) NOT NULL DEFAULT 0,
    refunded_amount NUMERIC(18,4) NOT NULL DEFAULT 0,
    phase TEXT NOT NULL,
    allocated_nodes_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    reason TEXT NOT NULL DEFAULT '',
    starts_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    cancel_requested BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pool_orders_ws ON pool_orders (workspace, created_at DESC);

CREATE TABLE IF NOT EXISTS outbox_events (
    id BIGSERIAL PRIMARY KEY,
    event_type TEXT NOT NULL,
    cluster TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    idempotency_key TEXT UNIQUE NOT NULL,
    payload_json JSONB NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_events (status, next_attempt_at);

CREATE TABLE IF NOT EXISTS metering_cursors (
    cluster TEXT PRIMARY KEY,
    next_page_token TEXT NOT NULL DEFAULT '',
    last_window_end TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS raw_usage_records (
    id BIGSERIAL PRIMARY KEY,
    cluster TEXT NOT NULL,
    record_id TEXT NOT NULL,
    workspace TEXT NOT NULL,
    workload_kind TEXT NOT NULL DEFAULT '',
    workload_name TEXT NOT NULL DEFAULT '',
    metric TEXT NOT NULL,
    quantity NUMERIC(24,8) NOT NULL,
    billed_quantity NUMERIC(24,8) NOT NULL DEFAULT 0,
    billing_mode TEXT NOT NULL DEFAULT '',
    instance_type TEXT NOT NULL DEFAULT '',
    resource_pool TEXT NOT NULL DEFAULT '',
    external_labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    window_start TIMESTAMPTZ NOT NULL,
    window_end TIMESTAMPTZ,
    pulled_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (cluster, record_id)
);

CREATE INDEX IF NOT EXISTS idx_raw_usage_ws_start ON raw_usage_records (workspace, window_start DESC);

CREATE TABLE IF NOT EXISTS billing_charges (
    charge_key TEXT PRIMARY KEY,
    cluster TEXT NOT NULL,
    record_id TEXT NOT NULL,
    workspace TEXT NOT NULL,
    metric TEXT NOT NULL,
    delta_quantity NUMERIC(24,8) NOT NULL,
    unit_price NUMERIC(18,6) NOT NULL,
    amount NUMERIC(18,4) NOT NULL,
    currency TEXT NOT NULL,
    rule_id TEXT NOT NULL DEFAULT '',
    wallet_tx_id TEXT NOT NULL DEFAULT '',
    charged_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS workspace_suspensions (
    workspace TEXT NOT NULL,
    cluster TEXT NOT NULL,
    suspended BOOLEAN NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    synced BOOLEAN NOT NULL DEFAULT FALSE,
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace, cluster)
);
