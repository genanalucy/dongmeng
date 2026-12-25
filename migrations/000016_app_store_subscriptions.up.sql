BEGIN;

-- App Store auto-renewable subscriptions grant a 'subscription' entitlement
-- whose period follows the App Store expiry instead of a fixed duration.
ALTER TABLE entitlements DROP CONSTRAINT entitlements_kind_valid;
ALTER TABLE entitlements ADD CONSTRAINT entitlements_kind_valid
    CHECK (kind IN ('trial', 'package', 'subscription'));
ALTER TABLE entitlements DROP CONSTRAINT entitlements_duration_valid;
ALTER TABLE entitlements ADD CONSTRAINT entitlements_duration_valid CHECK (
    (kind = 'trial' AND expires_at = starts_at + interval '3 days') OR
    (kind = 'package' AND expires_at = starts_at + interval '365 days') OR
    (kind = 'subscription' AND expires_at > starts_at)
);

-- One row per App Store subscription (originalTransactionId), bound to the
-- account that first submitted it. Its entitlement is extended on renewal and
-- revoked on refund.
CREATE TABLE app_store_subscriptions (
    original_transaction_id text PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entitlement_id uuid NOT NULL,
    product_id text NOT NULL,
    plan text NOT NULL,
    environment text NOT NULL,
    latest_transaction_id text NOT NULL,
    purchased_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CONSTRAINT app_store_subscriptions_entitlement_unique UNIQUE (entitlement_id),
    CONSTRAINT app_store_subscriptions_entitlement_owner
        FOREIGN KEY (entitlement_id, user_id) REFERENCES entitlements(id, user_id) ON DELETE CASCADE,
    CONSTRAINT app_store_subscriptions_ids_valid CHECK (
        length(original_transaction_id) BETWEEN 1 AND 64 AND
        length(latest_transaction_id) BETWEEN 1 AND 64 AND
        length(product_id) BETWEEN 1 AND 128
    ),
    CONSTRAINT app_store_subscriptions_plan_valid CHECK (plan IN ('pro', 'max')),
    CONSTRAINT app_store_subscriptions_environment_valid
        CHECK (environment IN ('Production', 'Sandbox', 'Xcode', 'LocalTesting')),
    CONSTRAINT app_store_subscriptions_period_valid CHECK (expires_at > purchased_at),
    CONSTRAINT app_store_subscriptions_updated_valid CHECK (updated_at >= created_at)
);
CREATE INDEX app_store_subscriptions_user_active_idx
    ON app_store_subscriptions (user_id, expires_at DESC) WHERE revoked_at IS NULL;

-- Log of processed App Store Server Notifications (V2). Processing is
-- idempotent, so this is an audit trail rather than a delivery gate.
CREATE TABLE app_store_notifications (
    notification_uuid text PRIMARY KEY,
    notification_type text NOT NULL,
    subtype text NOT NULL DEFAULT '',
    original_transaction_id text,
    received_at timestamptz NOT NULL,
    CONSTRAINT app_store_notifications_uuid_valid CHECK (length(notification_uuid) BETWEEN 1 AND 64),
    CONSTRAINT app_store_notifications_type_valid CHECK (length(notification_type) BETWEEN 1 AND 64 AND length(subtype) <= 64)
);

COMMIT;
