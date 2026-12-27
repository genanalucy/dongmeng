BEGIN;

-- What users write on the "report a problem" screen. The id is chosen by the
-- client, so sending again after a lost answer does not file it twice.
CREATE TABLE feedback_messages (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message text NOT NULL,
    diagnostics text,
    platform text,
    app_version text,
    created_at timestamptz NOT NULL,
    CONSTRAINT feedback_messages_message_valid CHECK (char_length(message) BETWEEN 1 AND 2000),
    CONSTRAINT feedback_messages_diagnostics_valid CHECK (diagnostics IS NULL OR octet_length(diagnostics) BETWEEN 1 AND 32768),
    CONSTRAINT feedback_messages_platform_valid CHECK (platform IS NULL OR char_length(platform) BETWEEN 1 AND 32),
    CONSTRAINT feedback_messages_app_version_valid CHECK (app_version IS NULL OR char_length(app_version) BETWEEN 1 AND 32)
);

CREATE INDEX feedback_messages_created_idx ON feedback_messages (created_at DESC, id DESC);
CREATE INDEX feedback_messages_user_created_idx ON feedback_messages (user_id, created_at DESC);

COMMIT;
