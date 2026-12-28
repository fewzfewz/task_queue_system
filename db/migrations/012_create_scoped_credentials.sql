CREATE TABLE IF NOT EXISTS client_api_credentials (
    id UUID PRIMARY KEY,
    tenant_id VARCHAR(255) NOT NULL,
    name VARCHAR(128) NOT NULL,
    key_hash VARCHAR(64) NOT NULL UNIQUE,
    scopes TEXT[] NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    CONSTRAINT client_api_credentials_scopes_nonempty CHECK (cardinality(scopes) > 0)
);

CREATE INDEX IF NOT EXISTS idx_client_api_credentials_tenant
    ON client_api_credentials (tenant_id, created_at DESC);
