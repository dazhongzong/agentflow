BEGIN;
ALTER TABLE web_accounts
    ADD COLUMN disabled boolean NOT NULL DEFAULT false,
    ADD COLUMN paused boolean NOT NULL DEFAULT false,
    ADD COLUMN blocked text[] NOT NULL DEFAULT '{}';
CREATE TABLE platform_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor uuid NOT NULL REFERENCES users(id),
    tenant_id uuid NOT NULL REFERENCES tenants(id),
    resource text NOT NULL,
    blocked boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMIT;
