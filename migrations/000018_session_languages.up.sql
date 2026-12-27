-- Usage statistics: remember which language pair each translation session used,
-- and index sessions by owner and start time for the per-day usage summary.
-- Both columns stay NULL for sessions created before this migration or by
-- clients that do not send a language pair.
BEGIN;

ALTER TABLE translation_sessions ADD COLUMN IF NOT EXISTS source_language text;
ALTER TABLE translation_sessions ADD COLUMN IF NOT EXISTS target_language text;
ALTER TABLE translation_sessions ADD CONSTRAINT translation_sessions_languages_valid CHECK (
    (source_language IS NULL AND target_language IS NULL)
    -- IS NOT NULL is spelled out: with one side NULL the length checks are
    -- unknown, and CHECK lets unknown through, so half a pair would slip in.
    OR (source_language IS NOT NULL AND target_language IS NOT NULL
        AND char_length(source_language) BETWEEN 2 AND 16 AND char_length(target_language) BETWEEN 2 AND 16)
);
CREATE INDEX IF NOT EXISTS translation_sessions_user_created_idx ON translation_sessions (user_id, created_at DESC, id DESC);

COMMIT;
