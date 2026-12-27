BEGIN;

-- What a user chose on the "customize" screen: the mode the app opens in and
-- the saved language pairs, the default one first. One row per account.
CREATE TABLE translation_preferences (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    start_mode text NOT NULL,
    language_pairs jsonb NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT translation_preferences_start_mode_valid CHECK (start_mode IN ('solo', 'face_to_face')),
    CONSTRAINT translation_preferences_language_pairs_valid CHECK (
        jsonb_typeof(language_pairs) = 'array' AND jsonb_array_length(language_pairs) BETWEEN 1 AND 50
    )
);

-- Production runs the API as a restricted role, see 000026.
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'dngmeng_cloud_api') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE translation_preferences TO dngmeng_cloud_api;
    END IF;
END $$;

COMMIT;
