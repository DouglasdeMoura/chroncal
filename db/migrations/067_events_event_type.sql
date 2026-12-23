-- +goose Up
-- event_type holds the Notion Calendar event type: EVENT, FOCUS, OOO, or
-- BIRTHDAY. It drives the type chip in the TUI and round-trips through
-- X-CHRONCAL-EVENT-TYPE. Existing rows default to EVENT. Empty is
-- accepted for legacy raw inserts and reads as EVENT.
ALTER TABLE events ADD COLUMN event_type TEXT NOT NULL DEFAULT 'EVENT'
    CHECK(event_type IN ('EVENT','FOCUS','OOO','BIRTHDAY',''));

-- A build before the two columns stored X-CHRONCAL-MEETING-NOTE and
-- X-CHRONCAL-EVENT-TYPE as extra properties. The export now writes the
-- columns and skips those rows, so move the values into the columns.
-- The first row of each event wins. The TEXT escapes of the value go.
UPDATE events SET meeting_note = (
    SELECT replace(replace(replace(replace(x.value, '\,', ','), '\;', ';'), '\n', char(10)), '\N', char(10))
    FROM x_properties x
    WHERE x.owner_type = 'event' AND x.owner_id = events.id AND x.name = 'X-CHRONCAL-MEETING-NOTE'
    ORDER BY x.id LIMIT 1)
WHERE COALESCE(meeting_note, '') = ''
  AND EXISTS (SELECT 1 FROM x_properties x
              WHERE x.owner_type = 'event' AND x.owner_id = events.id AND x.name = 'X-CHRONCAL-MEETING-NOTE');

UPDATE events SET event_type = (
    SELECT upper(trim(x.value))
    FROM x_properties x
    WHERE x.owner_type = 'event' AND x.owner_id = events.id AND x.name = 'X-CHRONCAL-EVENT-TYPE'
    ORDER BY x.id LIMIT 1)
WHERE (
    SELECT upper(trim(x.value))
    FROM x_properties x
    WHERE x.owner_type = 'event' AND x.owner_id = events.id AND x.name = 'X-CHRONCAL-EVENT-TYPE'
    ORDER BY x.id LIMIT 1) IN ('EVENT','FOCUS','OOO','BIRTHDAY');

DELETE FROM x_properties
WHERE owner_type = 'event' AND name IN ('X-CHRONCAL-MEETING-NOTE', 'X-CHRONCAL-EVENT-TYPE');

-- +goose Down
ALTER TABLE events DROP COLUMN event_type;
