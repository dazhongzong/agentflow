BEGIN;

CREATE TABLE tenants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9_-]{0,62}$')
);

CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$')
);

CREATE TABLE memberships (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL REFERENCES users (id),
    role text NOT NULL CHECK (role IN ('admin', 'member')),
    PRIMARY KEY (tenant_id, user_id)
);

CREATE TABLE operator_credentials (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users (id),
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '168 hours')
);

CREATE UNIQUE INDEX operator_credentials_one_unrevoked_per_user
    ON operator_credentials (user_id) WHERE revoked_at IS NULL;

CREATE TABLE api_keys (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    prefix text NOT NULL CHECK (prefix = 'af_key_'),
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    scopes jsonb NOT NULL CHECK (scopes IN (
        '["chat:completions"]'::jsonb, '["models:read"]'::jsonb,
        '["chat:completions", "models:read"]'::jsonb
    )),
    status text NOT NULL CHECK (status IN ('active', 'retiring', 'revoked')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    grace_until timestamptz,
    revoked_at timestamptz,
    rotated_from uuid,
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, rotated_from),
    FOREIGN KEY (tenant_id, rotated_from) REFERENCES api_keys (tenant_id, id),
    CHECK (rotated_from IS NULL OR rotated_from <> id),
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '2160 hours'),
    CHECK (
        (status = 'active' AND grace_until IS NULL AND revoked_at IS NULL) OR
        (status = 'retiring' AND grace_until IS NOT NULL AND grace_until <= expires_at AND revoked_at IS NULL) OR
        (status = 'revoked' AND grace_until IS NULL AND revoked_at IS NOT NULL)
    )
);

CREATE TABLE audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    actor_user_id uuid REFERENCES users (id),
    source text NOT NULL CHECK (source IN ('operator', 'local_cli')),
    action text NOT NULL CHECK (action IN (
        'key.issue', 'key.rotate', 'key.revoke', 'operator.bootstrap', 'operator.reissue', 'operator.revoke'
    )),
    target_id uuid NOT NULL,
    related_id uuid,
    request_id text,
    created_at timestamptz NOT NULL,
    CHECK ((source = 'operator' AND actor_user_id IS NOT NULL AND request_id IS NOT NULL) OR
           (source = 'local_cli' AND actor_user_id IS NULL AND request_id IS NULL))
);

COMMIT;
