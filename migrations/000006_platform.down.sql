BEGIN;
DROP TABLE platform_audit;
ALTER TABLE web_accounts DROP COLUMN disabled, DROP COLUMN paused, DROP COLUMN blocked;
COMMIT;
