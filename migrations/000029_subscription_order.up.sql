BEGIN;

-- Apple renews up to a day before the paid period is over. previous_plan is
-- what the account still has until period_starts_at. latest_signed_at tells an
-- old copy of the latest transaction from a new one.
ALTER TABLE app_store_subscriptions
    ADD COLUMN previous_plan text CONSTRAINT app_store_subscriptions_previous_plan_valid CHECK (previous_plan IN ('pro', 'max')),
    ADD COLUMN latest_signed_at timestamptz;

COMMIT;
