BEGIN;
-- Single fixed mock pool. No tenant role implies a pool grant.
CREATE TABLE route_versions (
 version bigint PRIMARY KEY CHECK(version>0),
 a integer NOT NULL CHECK(a BETWEEN 1 AND 1000),
 b integer NOT NULL CHECK(b BETWEEN 1 AND 1000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE route_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 credential uuid NOT NULL REFERENCES operator_credentials(id),
 capability text NOT NULL CHECK(capability IN ('read','propose','approve')),
 delegation bytea UNIQUE,
 expires timestamptz NOT NULL,
 revoked boolean NOT NULL DEFAULT false,
 CHECK (capability!='approve' OR delegation IS NULL)
);
CREATE TABLE route_changes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 proposer uuid NOT NULL REFERENCES route_grants(id),
 nonce text NOT NULL,
 base bigint NOT NULL REFERENCES route_versions(version),
 a integer NOT NULL, b integer NOT NULL, rollback boolean NOT NULL,
 evidence jsonb NOT NULL, expires timestamptz NOT NULL,
 approver uuid REFERENCES route_grants(id),
 rejected boolean NOT NULL DEFAULT false,
 applied bigint UNIQUE REFERENCES route_versions(version),
 verification jsonb,
 UNIQUE(proposer,nonce)
);
CREATE TABLE route_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 actor uuid NOT NULL REFERENCES route_grants(id),
 action text NOT NULL, change_id uuid NOT NULL REFERENCES route_changes(id),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMIT;
