-- +goose Up
ALTER TABLE calendars ADD COLUMN alarms_muted INTEGER NOT NULL DEFAULT 0 CHECK (alarms_muted IN (0, 1));

-- +goose Down
ALTER TABLE calendars DROP COLUMN alarms_muted;
