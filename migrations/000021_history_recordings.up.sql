BEGIN;

-- Optional cloud copies of conversation recordings. The audio is an encrypted
-- file named after id in RECORDINGS_DIR; this table holds only metadata.
--
-- A row exists before its file is created and outlives it, so no file is ever
-- unaccounted for:
--   uploading  stored_at IS NULL       (reserves byte_size of the user's quota)
--   stored     stored_at set, deleted_at IS NULL
--   deleted    deleted_at set; file_removed_at is set once the file is gone
CREATE TABLE history_recordings (
    id uuid PRIMARY KEY,
    -- Not ON DELETE CASCADE: dropping the row would orphan the file. The
    -- application never removes users rows (see 000010).
    user_id uuid NOT NULL REFERENCES users(id),
    -- No foreign key: a recording may belong to a session without any
    -- completed turn, which history_sessions has never seen.
    session_id uuid NOT NULL,
    recording_id uuid NOT NULL,
    key_version integer NOT NULL,
    byte_size bigint NOT NULL,
    content_type text NOT NULL,
    duration_ms bigint,
    started_at timestamptz,
    -- Keyed digest of the audio, used only to recognise a repeated upload.
    content_mac bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    stored_at timestamptz,
    deleted_at timestamptz,
    file_removed_at timestamptz,
    CONSTRAINT history_recordings_key_version_positive CHECK (key_version >= 1),
    CONSTRAINT history_recordings_byte_size_positive CHECK (byte_size > 0),
    CONSTRAINT history_recordings_content_type_valid CHECK (content_type = 'audio/mp4'),
    -- A tombstone keeps only identifiers, size and row timestamps.
    CONSTRAINT history_recordings_shape CHECK (
        (deleted_at IS NULL AND duration_ms IS NOT NULL AND duration_ms > 0 AND started_at IS NOT NULL
            AND ((stored_at IS NULL AND content_mac IS NULL)
                OR (stored_at IS NOT NULL AND content_mac IS NOT NULL AND octet_length(content_mac) = 32)))
        OR (deleted_at IS NOT NULL AND stored_at IS NOT NULL
            AND duration_ms IS NULL AND started_at IS NULL AND content_mac IS NULL)
    ),
    CONSTRAINT history_recordings_tombstone_valid CHECK (deleted_at IS NULL OR deleted_at >= created_at),
    CONSTRAINT history_recordings_file_removed_valid CHECK (file_removed_at IS NULL OR deleted_at IS NOT NULL)
);

-- One stored recording per client id, forever: the tombstone stays in the
-- index so a stale upload cannot bring a deleted recording back.
CREATE UNIQUE INDEX history_recordings_client_id_idx
    ON history_recordings (user_id, session_id, recording_id)
    WHERE stored_at IS NOT NULL;

-- Per-user quota (count and bytes) over stored recordings and uploads.
CREATE INDEX history_recordings_user_live_idx
    ON history_recordings (user_id)
    WHERE deleted_at IS NULL;

-- Files still to be removed: deleted recordings and abandoned uploads.
CREATE INDEX history_recordings_cleanup_idx
    ON history_recordings (id)
    WHERE file_removed_at IS NULL AND (deleted_at IS NOT NULL OR stored_at IS NULL);

COMMIT;
