BEGIN;

DROP TABLE IF EXISTS app_store_notifications;
DROP TABLE IF EXISTS app_store_subscriptions;

-- Subscription entitlements cannot satisfy the original constraints.
DELETE FROM entitlements WHERE kind = 'subscription';
ALTER TABLE entitlements DROP CONSTRAINT entitlements_duration_valid;
ALTER TABLE entitlements ADD CONSTRAINT entitlements_duration_valid CHECK (
    (kind = 'trial' AND expires_at = starts_at + interval '3 days') OR
    (kind = 'package' AND expires_at = starts_at + interval '365 days')
);
ALTER TABLE entitlements DROP CONSTRAINT entitlements_kind_valid;
ALTER TABLE entitlements ADD CONSTRAINT entitlements_kind_valid CHECK (kind IN ('trial', 'package'));

COMMIT;
