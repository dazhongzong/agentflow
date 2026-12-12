BEGIN;

CREATE TABLE accounts (
    tenant_id uuid PRIMARY KEY REFERENCES tenants(id),
    initial bigint NOT NULL CHECK (initial >= 0),
    available bigint NOT NULL CHECK (available >= 0),
    held bigint NOT NULL DEFAULT 0 CHECK (held >= 0),
    spent bigint NOT NULL DEFAULT 0 CHECK (spent >= 0),
    CHECK (available <= initial AND held <= initial - available AND spent = initial - available - held)
);

CREATE TABLE price_versions (
    tenant_id uuid NOT NULL REFERENCES accounts(tenant_id),
    model text NOT NULL CHECK (model <> ''),
    version text NOT NULL CHECK (version <> ''),
    input_rate bigint NOT NULL CHECK (input_rate >= 0),
    output_rate bigint NOT NULL CHECK (output_rate >= 0),
    PRIMARY KEY (tenant_id, model, version)
);

CREATE TABLE requests (
    tenant_id uuid NOT NULL REFERENCES accounts(tenant_id),
    request_id text NOT NULL CHECK (length(request_id) BETWEEN 1 AND 100),
    model text NOT NULL,
    price_version text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id, request_id),
    FOREIGN KEY (tenant_id, model, price_version) REFERENCES price_versions(tenant_id, model, version)
);

CREATE TABLE reservations (
    tenant_id uuid NOT NULL,
    request_id text NOT NULL,
    amount bigint NOT NULL CHECK (amount > 0),
    charge bigint CHECK (charge >= 0 AND charge <= amount),
    state text NOT NULL CHECK (state IN ('reserved', 'pending', 'settled', 'released')),
    reason text NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, request_id),
    FOREIGN KEY (tenant_id, request_id) REFERENCES requests(tenant_id, request_id),
    CHECK ((state IN ('reserved', 'pending') AND charge IS NULL)
        OR (state = 'settled' AND charge IS NOT NULL)
        OR (state = 'released' AND charge IS NOT NULL AND charge = 0))
);
CREATE INDEX reservations_open ON reservations(tenant_id, request_id)
    WHERE state IN ('reserved', 'pending');

CREATE TABLE usage_records (
    tenant_id uuid NOT NULL,
    request_id text NOT NULL,
    source text NOT NULL CHECK (source IN ('provider', 'reconcile')),
    kind text NOT NULL CHECK (kind IN ('known', 'unknown', 'not_executed')),
    input_tokens bigint CHECK (input_tokens BETWEEN 0 AND 1000000000),
    output_tokens bigint CHECK (output_tokens BETWEEN 0 AND 1000000000),
    evidence_ref text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id, request_id, source),
    FOREIGN KEY (tenant_id, request_id) REFERENCES reservations(tenant_id, request_id),
    CHECK ((kind = 'known' AND input_tokens IS NOT NULL AND output_tokens IS NOT NULL
             AND input_tokens + output_tokens BETWEEN 1 AND 1000000000)
         OR (kind <> 'known' AND input_tokens IS NULL AND output_tokens IS NULL)),
    CHECK ((source = 'provider' AND evidence_ref = '') OR
           (source = 'reconcile' AND kind <> 'unknown' AND evidence_ref ~ '^[A-Za-z0-9._:-]{1,120}$'))
);

CREATE TABLE ledger_entries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES accounts(tenant_id),
    request_id text,
    kind text NOT NULL CHECK (kind IN ('open', 'reserve', 'settle', 'release')),
    available_delta bigint NOT NULL,
    held_delta bigint NOT NULL,
    spent_delta bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    FOREIGN KEY (tenant_id, request_id) REFERENCES reservations(tenant_id, request_id),
    UNIQUE (tenant_id, request_id, kind),
    CHECK ((kind = 'open' AND request_id IS NULL AND available_delta >= 0 AND held_delta = 0 AND spent_delta = 0)
        OR (request_id IS NOT NULL AND (
            (kind = 'reserve' AND held_delta > 0 AND available_delta = -held_delta AND spent_delta = 0)
            OR (kind IN ('settle', 'release') AND held_delta < 0 AND available_delta >= 0 AND spent_delta >= 0
                AND available_delta::numeric + spent_delta = -held_delta::numeric
                AND (kind <> 'release' OR spent_delta = 0)))))
);
CREATE UNIQUE INDEX ledger_one_open_per_account ON ledger_entries(tenant_id) WHERE kind = 'open';
CREATE UNIQUE INDEX ledger_one_terminal_per_request ON ledger_entries(tenant_id, request_id)
    WHERE kind IN ('settle', 'release');

CREATE FUNCTION billing_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'billing history is immutable' USING ERRCODE = '23514';
END;
$$;
CREATE TRIGGER price_versions_immutable BEFORE UPDATE OR DELETE ON price_versions
    FOR EACH ROW EXECUTE FUNCTION billing_immutable();
CREATE TRIGGER request_price_snapshot_immutable BEFORE UPDATE OF tenant_id, request_id, model, price_version ON requests
    FOR EACH ROW EXECUTE FUNCTION billing_immutable();
CREATE TRIGGER usage_records_immutable BEFORE UPDATE OR DELETE ON usage_records
    FOR EACH ROW EXECUTE FUNCTION billing_immutable();
CREATE TRIGGER ledger_entries_immutable BEFORE UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW EXECUTE FUNCTION billing_immutable();

COMMIT;
