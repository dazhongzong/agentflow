BEGIN;
ALTER TABLE route_changes ADD recovery boolean NOT NULL DEFAULT false;
ALTER TABLE route_audit ALTER COLUMN change_id DROP NOT NULL;
COMMIT;
