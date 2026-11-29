BEGIN;

DROP INDEX logs_account_key_created_id_idx;
ALTER TABLE logs DROP COLUMN api_key_id;

COMMIT;
