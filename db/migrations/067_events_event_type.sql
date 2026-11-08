-- +goose Up
-- event_type holds the Notion Calendar event type: EVENT, FOCUS, OOO, or
-- BIRTHDAY. It drives the type chip in the TUI and round-trips through
-- X-CHRONCAL-EVENT-TYPE. Existing rows default to EVENT. Empty is
-- accepted for legacy raw inserts and reads as EVENT.
ALTER TABLE events ADD COLUMN event_type TEXT NOT NULL DEFAULT 'EVENT'
    CHECK(event_type IN ('EVENT','FOCUS','OOO','BIRTHDAY',''));

-- +goose Down
ALTER TABLE events DROP COLUMN event_type;
