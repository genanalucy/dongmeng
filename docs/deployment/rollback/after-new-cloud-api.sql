-- Run this when the newer cloud-api is deployed again after
-- before-old-cloud-api.sql, before starting it, as the database owner.
\set ON_ERROR_STOP on
BEGIN;
INSERT INTO history_changes OVERRIDING SYSTEM VALUE SELECT * FROM history_changes_set_aside;
INSERT INTO history_operations SELECT * FROM history_operations_set_aside;
DROP TABLE history_operations_set_aside, history_changes_set_aside;
COMMIT;
