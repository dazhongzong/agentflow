BEGIN;
DROP TABLE ledger_entries, usage_records, reservations, requests, price_versions, accounts;
DROP FUNCTION billing_immutable();
COMMIT;
