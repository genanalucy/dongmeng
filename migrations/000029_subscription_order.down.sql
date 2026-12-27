BEGIN;

ALTER TABLE app_store_subscriptions DROP COLUMN IF EXISTS previous_plan, DROP COLUMN IF EXISTS latest_signed_at;

COMMIT;
