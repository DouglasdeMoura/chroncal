-- +goose Up
-- alarms_muted is a local mute of every alarm of the calendar (issue #970).
-- Each row of calendar_alarm_mutes is one mute: muted_at is the time of the
-- mute, and unmuted_at is the time of the unmute, NULL while the mute holds.
-- Both are RFC 3339 UTC. A trigger in [muted_at, unmuted_at) never notifies,
-- and the unmute dismisses each snooze that ended in that window. A trigger
-- before the mute and a trigger after the unmute notify as usual. Sync and
-- export do not read the column or the table. The rows stay, because alarm
-- missed reads windows of any age.
ALTER TABLE calendars ADD COLUMN alarms_muted INTEGER NOT NULL DEFAULT 0 CHECK (alarms_muted IN (0, 1));

CREATE TABLE calendar_alarm_mutes (
    id INTEGER PRIMARY KEY,
    calendar_id INTEGER NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
    muted_at TEXT NOT NULL,
    unmuted_at TEXT
);
CREATE INDEX idx_calendar_alarm_mutes_calendar ON calendar_alarm_mutes(calendar_id);

-- +goose Down
DROP TABLE calendar_alarm_mutes;
ALTER TABLE calendars DROP COLUMN alarms_muted;
