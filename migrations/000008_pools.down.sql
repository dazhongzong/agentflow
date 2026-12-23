BEGIN;
-- Refuse to collapse named pools into Mock or discard their history.
DO $$ BEGIN
 IF EXISTS (SELECT FROM route_versions WHERE pool_id<>'mock') OR EXISTS (SELECT FROM route_grants WHERE pool_id<>'mock') THEN
  RAISE EXCEPTION 'named pools exist; refusing unsafe downgrade';
 END IF;
END $$;
ALTER TABLE route_changes DROP COLUMN pool_id, DROP COLUMN weights,
 ALTER COLUMN a SET NOT NULL, ALTER COLUMN b SET NOT NULL;
ALTER TABLE route_versions DROP COLUMN pool_id, DROP COLUMN weights,
 ALTER COLUMN a SET NOT NULL, ALTER COLUMN b SET NOT NULL, ADD PRIMARY KEY(version);
ALTER TABLE route_changes ADD UNIQUE(applied),
 ADD FOREIGN KEY(base) REFERENCES route_versions(version),
 ADD FOREIGN KEY(applied) REFERENCES route_versions(version);
ALTER TABLE route_grants DROP COLUMN pool_id;
COMMIT;
