BEGIN;

-- Deleting a session now also deletes its older rows in history_changes, which
-- point only at tombstones. An operation keeps the cursor it was answered with,
-- so a repeated push still gets the same answer; that cursor no longer has to
-- exist.
ALTER TABLE history_operations DROP CONSTRAINT IF EXISTS history_operations_cursor_fkey;

-- Both repeat a primary key and nothing references them. Every saved sentence
-- paid for them.
ALTER TABLE history_operations DROP CONSTRAINT IF EXISTS history_operations_id_user_unique;
ALTER TABLE history_turns DROP CONSTRAINT IF EXISTS history_turns_id_user_unique;

-- See 000026: the restricted role needs the right to delete changes.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'dngmeng_cloud_api') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE history_changes TO dngmeng_cloud_api;
    END IF;
END $$;

COMMIT;
