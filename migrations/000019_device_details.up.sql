BEGIN;

-- What each device reports about itself (X-LiveTrans-* headers on sign-in
-- and token refresh), and which device holds each refresh token family, so
-- the account center can list devices by model and sign one out remotely.
ALTER TABLE user_devices ADD COLUMN platform text;
ALTER TABLE user_devices ADD COLUMN model text;
ALTER TABLE user_devices ADD COLUMN app_version text;
ALTER TABLE user_devices ADD COLUMN virtual text;
ALTER TABLE user_devices ADD COLUMN signed_out_at timestamptz;
ALTER TABLE user_devices ADD CONSTRAINT user_devices_platform_valid
    CHECK (platform IS NULL OR platform IN ('ios', 'ipados', 'android', 'windows', 'macos', 'linux', 'chromeos', 'web'));
ALTER TABLE user_devices ADD CONSTRAINT user_devices_model_valid
    CHECK (model IS NULL OR char_length(model) BETWEEN 1 AND 64);
ALTER TABLE user_devices ADD CONSTRAINT user_devices_virtual_valid
    CHECK (virtual IS NULL OR virtual IN ('simulator', 'emulator', 'vmware', 'virtualbox', 'parallels', 'hyperv', 'qemu', 'utm', 'other'));
ALTER TABLE user_devices ADD CONSTRAINT user_devices_app_version_valid
    CHECK (app_version IS NULL OR char_length(app_version) BETWEEN 1 AND 32);

ALTER TABLE refresh_tokens ADD COLUMN install_id text;
ALTER TABLE refresh_tokens ADD CONSTRAINT refresh_tokens_install_id_valid
    CHECK (install_id IS NULL OR length(btrim(install_id)) BETWEEN 1 AND 128);
CREATE INDEX refresh_tokens_user_install_idx ON refresh_tokens (user_id, install_id) WHERE revoked_at IS NULL;

COMMIT;
