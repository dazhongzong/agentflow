BEGIN;
ALTER TABLE route_grants DROP COLUMN can_recover;
ALTER TABLE route_audit ALTER COLUMN change_id SET NOT NULL;
ALTER TABLE route_changes DROP COLUMN recovery;
COMMIT;
