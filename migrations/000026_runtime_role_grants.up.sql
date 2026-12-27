BEGIN;

-- Production runs the API as a restricted role. Like 000013 and 000015, tables
-- added since then need explicit rights, or every request that touches them
-- fails with "permission denied".
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'dngmeng_cloud_api') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE
            apple_identities,
            app_store_subscriptions,
            app_store_notifications,
            history_projects,
            history_recordings,
            translation_session_audio,
            email_sign_in_codes,
            feedback_messages
        TO dngmeng_cloud_api;
        -- Expired sign-ins and devices without one are now cleaned up.
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE refresh_tokens, user_devices TO dngmeng_cloud_api;
    END IF;
END $$;

COMMIT;
