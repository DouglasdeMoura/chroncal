-- +goose Up
-- alarms_muted is a local mute of every alarm of the calendar (issue #970).
-- alarms_unmuted_at is the time of the last unmute, in RFC 3339 UTC. A
-- trigger or a snooze end before it never notifies. Sync and export do
-- not read the two columns.
ALTER TABLE calendars ADD COLUMN alarms_muted INTEGER NOT NULL DEFAULT 0 CHECK (alarms_muted IN (0, 1));
ALTER TABLE calendars ADD COLUMN alarms_unmuted_at TEXT;

-- +goose Down
ALTER TABLE calendars DROP COLUMN alarms_unmuted_at;
ALTER TABLE calendars DROP COLUMN alarms_muted;
