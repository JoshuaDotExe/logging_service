BEGIN;

DROP INDEX logs_stream_created_id_idx;
ALTER TABLE logs DROP COLUMN stream_id;
CREATE INDEX logs_account_key_created_id_idx
    ON logs (account_id, api_key_id, created_at DESC, id DESC);

DROP INDEX api_keys_stream_created_idx;
ALTER TABLE api_keys
    DROP CONSTRAINT api_keys_name_length,
    DROP CONSTRAINT api_keys_stream_fk,
    DROP COLUMN name,
    DROP COLUMN stream_id;

DROP TABLE streams;

COMMIT;
