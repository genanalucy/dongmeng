BEGIN;
-- Project changes cannot exist without the project schema; drop them (and
-- their idempotency records, which reference the change cursor) first.
DELETE FROM history_operations WHERE cursor IN (
    SELECT cursor FROM history_changes WHERE action IN ('project.upsert', 'project.delete', 'session.project'));
DELETE FROM history_changes WHERE action IN ('project.upsert', 'project.delete', 'session.project');
ALTER TABLE history_changes
    DROP CONSTRAINT IF EXISTS history_changes_target_present,
    DROP CONSTRAINT IF EXISTS history_changes_action_valid,
    DROP COLUMN IF EXISTS project_id,
    ALTER COLUMN session_id SET NOT NULL;
ALTER TABLE history_changes
    ADD CONSTRAINT history_changes_action_valid CHECK (action IN ('turn.upsert', 'session.delete', 'title.patch'));
DROP INDEX IF EXISTS history_sessions_project_idx;
ALTER TABLE history_sessions
    DROP CONSTRAINT IF EXISTS history_sessions_project_owner_fk,
    DROP COLUMN IF EXISTS project_id;
DROP TABLE IF EXISTS history_projects;
COMMIT;
