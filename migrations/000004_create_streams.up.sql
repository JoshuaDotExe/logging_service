BEGIN;

-- A stream is the door; API keys are the keys that open it and their scopes
-- are what each key may do. Existing logs and keys cannot be assigned to a
-- stream, so this migration requires empty api_keys and logs tables.
CREATE TABLE streams (
    id          uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    account_id  text NOT NULL,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,

    CONSTRAINT streams_id_account_unique UNIQUE (id, account_id),
    CONSTRAINT streams_name_length
        CHECK (char_length(name) BETWEEN 1 AND 100),
    CONSTRAINT streams_description_length
        CHECK (char_length(description) <= 500)
);

CREATE INDEX streams_account_created_idx
    ON streams (account_id, created_at DESC, id DESC);

-- The composite foreign key guarantees a key can only open a stream owned by
-- the same account.
ALTER TABLE api_keys
    ADD COLUMN stream_id uuid NOT NULL,
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD CONSTRAINT api_keys_stream_fk
        FOREIGN KEY (stream_id, account_id) REFERENCES streams (id, account_id),
    ADD CONSTRAINT api_keys_name_length CHECK (char_length(name) <= 100);

CREATE INDEX api_keys_stream_created_idx
    ON api_keys (stream_id, created_at DESC, id DESC);

-- Logs keep api_key_id for provenance but are read and deleted by stream.
ALTER TABLE logs ADD COLUMN stream_id uuid NOT NULL;

DROP INDEX logs_account_key_created_id_idx;
CREATE INDEX logs_stream_created_id_idx
    ON logs (account_id, stream_id, created_at DESC, id DESC);

COMMIT;
