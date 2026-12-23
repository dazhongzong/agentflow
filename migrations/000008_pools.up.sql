BEGIN;
-- Preserve existing grants and history in the original Mock namespace.
ALTER TABLE route_grants ADD COLUMN pool_id text NOT NULL DEFAULT 'mock',
 ADD UNIQUE(pool_id,id);
ALTER TABLE route_changes DROP CONSTRAINT route_changes_base_fkey,
 DROP CONSTRAINT route_changes_applied_fkey, DROP CONSTRAINT route_changes_applied_key;
ALTER TABLE route_versions DROP CONSTRAINT route_versions_pkey,
 ADD COLUMN pool_id text NOT NULL DEFAULT 'mock',
 ADD COLUMN weights jsonb,
 ALTER COLUMN a DROP NOT NULL, ALTER COLUMN b DROP NOT NULL,
 ADD PRIMARY KEY(pool_id,version),
 ADD CHECK ((pool_id='mock' AND weights IS NULL AND a IS NOT NULL AND b IS NOT NULL)
 OR (pool_id<>'mock' AND weights IS NOT NULL AND jsonb_typeof(weights)='object' AND a IS NULL AND b IS NULL));
ALTER TABLE route_changes ADD COLUMN pool_id text NOT NULL DEFAULT 'mock',
 ADD COLUMN weights jsonb,
 ALTER COLUMN a DROP NOT NULL, ALTER COLUMN b DROP NOT NULL,
 ADD CHECK ((pool_id='mock' AND weights IS NULL AND a IS NOT NULL AND b IS NOT NULL)
 OR (pool_id<>'mock' AND weights IS NOT NULL AND jsonb_typeof(weights)='object' AND a IS NULL AND b IS NULL)),
 ADD UNIQUE(pool_id,applied),
 ADD FOREIGN KEY(pool_id,base) REFERENCES route_versions(pool_id,version),
 ADD FOREIGN KEY(pool_id,applied) REFERENCES route_versions(pool_id,version),
 ADD FOREIGN KEY(pool_id,proposer) REFERENCES route_grants(pool_id,id),
 ADD FOREIGN KEY(pool_id,approver) REFERENCES route_grants(pool_id,id);
COMMIT;
