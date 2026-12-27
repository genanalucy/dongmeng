BEGIN;

-- Rights on tables an older version does not use do no harm; the tables' own
-- down migrations remove them together with the tables.
SELECT 1;

COMMIT;
