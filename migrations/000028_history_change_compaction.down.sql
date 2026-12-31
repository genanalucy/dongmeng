BEGIN;

ALTER TABLE history_turns
    ADD CONSTRAINT history_turns_id_user_unique UNIQUE (id, user_id);
ALTER TABLE history_operations
    ADD CONSTRAINT history_operations_id_user_unique UNIQUE (operation_id, user_id);

-- NOT VALID: operations whose change is gone are kept, because they still stop
-- a repeated push from being applied twice. New rows are checked as before.
ALTER TABLE history_operations
    ADD CONSTRAINT history_operations_cursor_fkey FOREIGN KEY (cursor) REFERENCES history_changes(cursor) ON DELETE RESTRICT NOT VALID;

COMMIT;
