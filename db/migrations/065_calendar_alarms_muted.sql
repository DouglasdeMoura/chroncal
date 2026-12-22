-- +goose Up
-- alarms_muted is a local mute of every alarm of the calendar (issue #970).
-- alarms_muted_at is the start of the mute, in RFC 3339 UTC, and NULL
-- without a mute. No alarm of a muted calendar notifies. The unmute
-- delivers the alarms that came due during the mute quietly: they get a
-- fired state with no notification and stay in the pending list. Sync and
-- export do not read the two columns.
ALTER TABLE calendars ADD COLUMN alarms_muted INTEGER NOT NULL DEFAULT 0 CHECK (alarms_muted IN (0, 1));
ALTER TABLE calendars ADD COLUMN alarms_muted_at TEXT;

-- +goose Down
ALTER TABLE calendars DROP COLUMN alarms_muted_at;
ALTER TABLE calendars DROP COLUMN alarms_muted;
