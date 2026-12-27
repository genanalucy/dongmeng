-- Run this when the newer cloud-api is deployed again after
-- before-old-cloud-api.sql, before starting it, as the database owner.
\set ON_ERROR_STOP on
BEGIN;
INSERT INTO history_changes OVERRIDING SYSTEM VALUE SELECT * FROM history_changes_set_aside;
INSERT INTO history_operations SELECT * FROM history_operations_set_aside;
DROP TABLE history_operations_set_aside, history_changes_set_aside;
-- Accounts deleted meanwhile: the older cloud-api did not know these tables. An
-- Apple link left behind would refuse that person's next Sign in with Apple.
DELETE FROM apple_identities x USING users u WHERE u.id = x.user_id AND u.deleted_at IS NOT NULL;
DELETE FROM feedback_messages x USING users u WHERE u.id = x.user_id AND u.deleted_at IS NOT NULL;
DELETE FROM translation_preferences x USING users u WHERE u.id = x.user_id AND u.deleted_at IS NOT NULL;
UPDATE history_projects x SET key_version=NULL,nonce=NULL,ciphertext=NULL,updated_at=now(),deleted_at=GREATEST(now(),x.created_at)
    FROM users u WHERE u.id = x.user_id AND u.deleted_at IS NOT NULL AND x.deleted_at IS NULL;
-- The new cloud-api then removes the recordings' files.
UPDATE history_recordings x SET duration_ms=NULL,started_at=NULL,content_mac=NULL,deleted_at=GREATEST(now(),x.created_at)
    WHERE x.stored_at IS NOT NULL AND x.deleted_at IS NULL AND (
        EXISTS (SELECT 1 FROM history_sessions s WHERE s.id = x.session_id AND s.user_id = x.user_id AND s.deleted_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = x.user_id AND u.deleted_at IS NOT NULL));
COMMIT;
