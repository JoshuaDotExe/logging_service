BEGIN;

ALTER TABLE logs ADD COLUMN api_key_id uuid;

CREATE INDEX logs_account_key_created_id_idx
    ON logs (account_id, api_key_id, created_at DESC, id DESC);

COMMIT;
