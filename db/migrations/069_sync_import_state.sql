-- +goose Up
-- import_state tells whether the last import read the whole server object
-- (issue #1022). A push of a local copy that misses a component deletes that
-- component on the server.
--   - 0: complete. The import read each component.
--   - 1: not checked. The row is from before this migration. The first PUT, or
--     the source delete of a move, reads the object first.
--   - 2: partial. The import skipped a component. The item is locked.
-- import_problem holds the reason of the state 2 for the message.
ALTER TABLE sync_resources ADD COLUMN import_state INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_resources ADD COLUMN import_problem TEXT NOT NULL DEFAULT '';
UPDATE sync_resources SET import_state = 1 WHERE remote_url != '';

-- +goose Down
ALTER TABLE sync_resources DROP COLUMN import_problem;
ALTER TABLE sync_resources DROP COLUMN import_state;
