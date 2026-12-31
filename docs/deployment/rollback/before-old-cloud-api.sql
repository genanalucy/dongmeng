-- Run this only when going back from the version with projects (migration
-- 000021) to an older cloud-api, with cloud-api stopped, as the database owner.
--
-- An older cloud-api refuses the whole history sync of a user as soon as it
-- meets a project change, which has no session. This sets those rows and their
-- operation records aside. Nothing is lost: after-new-cloud-api.sql puts them
-- back.
\set ON_ERROR_STOP on
BEGIN;
CREATE TABLE history_operations_set_aside AS
    SELECT o.* FROM history_operations o JOIN history_changes c ON c.cursor = o.cursor WHERE c.session_id IS NULL;
CREATE TABLE history_changes_set_aside AS
    SELECT * FROM history_changes WHERE session_id IS NULL;
DELETE FROM history_operations o USING history_changes c WHERE c.cursor = o.cursor AND c.session_id IS NULL;
-- Deleting a change looks for operations that still point at it. Without this
-- index that reads the whole table once per row, which takes hours.
CREATE INDEX history_operations_rollback_idx ON history_operations (cursor);
DELETE FROM history_changes WHERE session_id IS NULL;
DROP INDEX history_operations_rollback_idx;
SELECT count(*) AS set_aside FROM history_changes_set_aside;
COMMIT;
