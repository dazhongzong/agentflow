CREATE TABLE web_accounts (
    user_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL UNIQUE,
    password_hash bytea NOT NULL,
    FOREIGN KEY (tenant_id,user_id) REFERENCES memberships(tenant_id,user_id)
);
