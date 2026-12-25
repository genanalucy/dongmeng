BEGIN;

DROP INDEX IF EXISTS refresh_tokens_user_install_idx;
ALTER TABLE refresh_tokens DROP CONSTRAINT IF EXISTS refresh_tokens_install_id_valid;
ALTER TABLE refresh_tokens DROP COLUMN IF EXISTS install_id;
ALTER TABLE user_devices DROP CONSTRAINT IF EXISTS user_devices_app_version_valid;
ALTER TABLE user_devices DROP CONSTRAINT IF EXISTS user_devices_virtual_valid;
ALTER TABLE user_devices DROP CONSTRAINT IF EXISTS user_devices_model_valid;
ALTER TABLE user_devices DROP CONSTRAINT IF EXISTS user_devices_platform_valid;
ALTER TABLE user_devices DROP COLUMN IF EXISTS signed_out_at;
ALTER TABLE user_devices DROP COLUMN IF EXISTS virtual;
ALTER TABLE user_devices DROP COLUMN IF EXISTS app_version;
ALTER TABLE user_devices DROP COLUMN IF EXISTS model;
ALTER TABLE user_devices DROP COLUMN IF EXISTS platform;

COMMIT;
