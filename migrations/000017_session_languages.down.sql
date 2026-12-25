BEGIN;

DROP INDEX IF EXISTS translation_sessions_user_created_idx;
ALTER TABLE translation_sessions DROP CONSTRAINT IF EXISTS translation_sessions_languages_valid;
ALTER TABLE translation_sessions DROP COLUMN IF EXISTS target_language;
ALTER TABLE translation_sessions DROP COLUMN IF EXISTS source_language;

COMMIT;
