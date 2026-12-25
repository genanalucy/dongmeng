BEGIN;

-- The start of the subscription's current billing period. purchased_at keeps
-- the first purchase; each renewal moves period_starts_at to that renewal's
-- purchase date, so the account center can show how much of the current
-- period has passed.
ALTER TABLE app_store_subscriptions ADD COLUMN period_starts_at timestamptz;
UPDATE app_store_subscriptions SET period_starts_at = purchased_at;
ALTER TABLE app_store_subscriptions ALTER COLUMN period_starts_at SET NOT NULL;
ALTER TABLE app_store_subscriptions ADD CONSTRAINT app_store_subscriptions_current_period_valid
    CHECK (period_starts_at >= purchased_at AND period_starts_at < expires_at);

COMMIT;
