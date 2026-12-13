-- +goose Up
-- CAP-AUTH-TOKEN-TTL (CR-017, F31): Manageable per-class token expiry policies,
-- additive class/expiry columns on sessions & devices, and deterministic
-- companion/subagent re-authorization requests.

-- 1. Additive class and lifetime metadata on sessions.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS token_class text NOT NULL DEFAULT 'web_session',
    ADD COLUMN IF NOT EXISTS max_expires_at timestamptz,
    ADD COLUMN IF NOT EXISTS idle_expires_at timestamptz,
    ADD COLUMN IF NOT EXISTS last_used_at timestamptz,
    ADD COLUMN IF NOT EXISTS device_id char(26),
    ADD COLUMN IF NOT EXISTS client_label text,
    ADD COLUMN IF NOT EXISTS reauth_required boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS reauth_reason text;

CREATE INDEX IF NOT EXISTS sessions_token_class_idx ON sessions (account_id, token_class);
CREATE INDEX IF NOT EXISTS sessions_device_idx ON sessions (device_id) WHERE device_id IS NOT NULL;

-- 2. Additive class and expiry metadata on devices.
ALTER TABLE devices
    ADD COLUMN IF NOT EXISTS token_class text NOT NULL DEFAULT 'companion_daemon',
    ADD COLUMN IF NOT EXISTS token_expires_at timestamptz,
    ADD COLUMN IF NOT EXISTS token_max_expires_at timestamptz,
    ADD COLUMN IF NOT EXISTS token_idle_expires_at timestamptz,
    ADD COLUMN IF NOT EXISTS reauth_required boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS reauth_reason text;

-- 3. Platform-wide default lifetimes and hard min/max bounds (global scope).
CREATE TABLE IF NOT EXISTS platform_token_policies (
    token_class text PRIMARY KEY
        CHECK (token_class IN (
            'web_session',
            'interactive_app',
            'companion_daemon',
            'subagent_worker',
            'api_key'
        )),
    min_access_ttl_sec integer NOT NULL CHECK (min_access_ttl_sec >= 60),
    max_access_ttl_sec integer NOT NULL CHECK (max_access_ttl_sec >= min_access_ttl_sec),
    default_access_ttl_sec integer NOT NULL
        CHECK (default_access_ttl_sec BETWEEN min_access_ttl_sec AND max_access_ttl_sec),
    min_max_lifetime_sec integer NOT NULL DEFAULT 300 CHECK (min_max_lifetime_sec >= 300),
    max_max_lifetime_sec integer NOT NULL CHECK (max_max_lifetime_sec >= min_max_lifetime_sec),
    default_max_lifetime_sec integer NOT NULL
        CHECK (default_max_lifetime_sec BETWEEN min_max_lifetime_sec AND max_max_lifetime_sec),
    min_idle_expiry_sec integer NOT NULL DEFAULT 60 CHECK (min_idle_expiry_sec >= 60),
    max_idle_expiry_sec integer NOT NULL DEFAULT 31536000 CHECK (max_idle_expiry_sec >= min_idle_expiry_sec),
    default_idle_expiry_sec integer NOT NULL
        CHECK (default_idle_expiry_sec BETWEEN min_idle_expiry_sec AND max_idle_expiry_sec),
    reauth_grace_sec integer NOT NULL DEFAULT 300 CHECK (reauth_grace_sec >= 0),
    updated_by text NOT NULL DEFAULT 'system',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- 4. Tenant-scoped manageable token lifetime policies (RLS enabled).
CREATE TABLE IF NOT EXISTS token_policies (
    id char(26) PRIMARY KEY,
    account_id char(26) NOT NULL REFERENCES accounts,
    token_class text NOT NULL
        CHECK (token_class IN (
            'web_session',
            'interactive_app',
            'companion_daemon',
            'subagent_worker',
            'api_key'
        )),
    access_ttl_sec integer NOT NULL CHECK (access_ttl_sec >= 60),
    max_lifetime_sec integer NOT NULL CHECK (max_lifetime_sec >= 300),
    idle_expiry_sec integer NOT NULL CHECK (idle_expiry_sec >= 60),
    reauth_grace_sec integer NOT NULL DEFAULT 300 CHECK (reauth_grace_sec >= 0),
    version bigint NOT NULL DEFAULT 1,
    updated_by text,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, token_class)
);

CREATE INDEX IF NOT EXISTS token_policies_acct_idx ON token_policies (account_id);
ALTER TABLE token_policies ENABLE ROW LEVEL SECURITY;

-- 5. Headless companion/subagent re-authorization requests (RLS enabled).
-- Never stores plaintext poll_secret: only SHA-256 hex in challenge_hash.
CREATE TABLE IF NOT EXISTS reauth_requests (
    id char(26) PRIMARY KEY,
    account_id char(26) NOT NULL REFERENCES accounts,
    user_id char(26) NOT NULL REFERENCES users,
    token_class text NOT NULL CHECK (token_class IN ('companion_daemon', 'subagent_worker')),
    device_id char(26) REFERENCES devices,
    bot_id char(26),
    run_id text,
    challenge_hash text NOT NULL,
    idempotency_hash text,
    reason text NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'consumed', 'expired')),
    approved_by text,
    approved_at timestamptz,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS reauth_requests_acct_idx ON reauth_requests (account_id);
CREATE INDEX IF NOT EXISTS reauth_requests_user_status_idx ON reauth_requests (account_id, user_id, status);
CREATE INDEX IF NOT EXISTS reauth_requests_expires_idx ON reauth_requests (expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS reauth_requests_idem_pending_uq
    ON reauth_requests (account_id, idempotency_hash)
    WHERE idempotency_hash IS NOT NULL AND status = 'pending';
ALTER TABLE reauth_requests ENABLE ROW LEVEL SECURITY;

-- +goose Down
DROP TABLE IF EXISTS reauth_requests;
DROP TABLE IF EXISTS token_policies;
DROP TABLE IF EXISTS platform_token_policies;

ALTER TABLE devices
    DROP COLUMN IF EXISTS reauth_reason,
    DROP COLUMN IF EXISTS reauth_required,
    DROP COLUMN IF EXISTS token_idle_expires_at,
    DROP COLUMN IF EXISTS token_max_expires_at,
    DROP COLUMN IF EXISTS token_expires_at,
    DROP COLUMN IF EXISTS token_class;

DROP INDEX IF EXISTS sessions_device_idx;
DROP INDEX IF EXISTS sessions_token_class_idx;

ALTER TABLE sessions
    DROP COLUMN IF EXISTS reauth_reason,
    DROP COLUMN IF EXISTS reauth_required,
    DROP COLUMN IF EXISTS client_label,
    DROP COLUMN IF EXISTS device_id,
    DROP COLUMN IF EXISTS last_used_at,
    DROP COLUMN IF EXISTS idle_expires_at,
    DROP COLUMN IF EXISTS max_expires_at,
    DROP COLUMN IF EXISTS token_class;
