BEGIN;

-- History projects group sessions (the iOS archive "项目"). A project's name,
-- colour and default languages are one opaque client JSON document sealed with
-- the same per-user AEAD as turns and titles; no plaintext project columns.
CREATE TABLE history_projects (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_version integer,
    nonce bytea,
    ciphertext bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CONSTRAINT history_projects_id_user_unique UNIQUE (id, user_id),
    -- A live project always carries its sealed document; a tombstone keeps
    -- only identifiers and timestamps.
    CONSTRAINT history_projects_ciphertext_shape CHECK (
        (key_version IS NULL AND nonce IS NULL AND ciphertext IS NULL AND deleted_at IS NOT NULL)
        OR (key_version >= 1 AND nonce IS NOT NULL AND ciphertext IS NOT NULL
            AND octet_length(nonce) = 12 AND octet_length(ciphertext) BETWEEN 16 AND 262144)
    ),
    CONSTRAINT history_projects_tombstone_valid CHECK (deleted_at IS NULL OR deleted_at >= created_at)
);

-- The live-project cap (domain.HistoryMaxLiveProjects) counts through this index.
CREATE INDEX history_projects_user_live_idx
    ON history_projects (user_id)
    WHERE deleted_at IS NULL;

-- A session belongs to at most one project of the same owner. Deleting a
-- project clears the assignment; the sessions themselves are kept.
ALTER TABLE history_sessions
    ADD COLUMN project_id uuid,
    ADD CONSTRAINT history_sessions_project_owner_fk FOREIGN KEY (project_id, user_id) REFERENCES history_projects(id, user_id);
CREATE INDEX history_sessions_project_idx
    ON history_sessions (user_id, project_id)
    WHERE project_id IS NOT NULL;

-- Project mutations ride the same cursor stream. A change names a session, a
-- project, or both (moving a session into a project).
ALTER TABLE history_changes
    ADD COLUMN project_id uuid,
    ALTER COLUMN session_id DROP NOT NULL,
    DROP CONSTRAINT history_changes_action_valid,
    ADD CONSTRAINT history_changes_action_valid CHECK (action IN ('turn.upsert', 'session.delete', 'title.patch', 'project.upsert', 'project.delete', 'session.project')),
    ADD CONSTRAINT history_changes_target_present CHECK (session_id IS NOT NULL OR project_id IS NOT NULL);

COMMIT;
