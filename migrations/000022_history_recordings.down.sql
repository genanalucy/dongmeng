BEGIN;

-- The encrypted files in RECORDINGS_DIR become unreadable without these rows;
-- the operator removes that directory separately.
DROP TABLE IF EXISTS history_recordings;

COMMIT;
