BEGIN;

-- Speech seconds the Agent measured, one row per Agent connection: a
-- face-to-face session opens a new connection for every turn. The Agent sends
-- a running total for its connection, so a repeated or late report can only
-- raise the same row. Monthly allowances add these rows up; sessions without
-- any row fall back to the client-reported usage_records.
CREATE TABLE translation_session_audio (
    session_id uuid NOT NULL REFERENCES translation_sessions(id) ON DELETE CASCADE,
    connection_id uuid NOT NULL,
    audio_seconds integer NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (session_id, connection_id),
    CONSTRAINT translation_session_audio_positive CHECK (audio_seconds > 0)
);

COMMIT;
