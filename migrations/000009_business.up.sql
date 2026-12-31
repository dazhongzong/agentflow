BEGIN;
CREATE TABLE business_versions (
 version bigint PRIMARY KEY CHECK (version > 0),
 actor text NOT NULL, created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 config jsonb NOT NULL, diff jsonb NOT NULL,
 state text NOT NULL CHECK(state IN ('review','queued','draining','active','failed','rejected')),
 reason text NOT NULL DEFAULT '', applied_at timestamptz
);
CREATE TABLE business_events (
 id bigserial PRIMARY KEY, version bigint NOT NULL REFERENCES business_versions,
 actor text NOT NULL, event text NOT NULL, created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMIT;
