BEGIN;

ALTER TABLE app_store_subscriptions DROP CONSTRAINT IF EXISTS app_store_subscriptions_current_period_valid;
ALTER TABLE app_store_subscriptions DROP COLUMN IF EXISTS period_starts_at;

COMMIT;
