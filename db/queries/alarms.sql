-- name: CreateAlarm :one
INSERT INTO event_alarms (event_id, uid, action, trigger_value, description, summary, repeat, duration, related, acknowledged, attach_uri, attach_fmttype, attach_binary)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: ListAlarmsByEventID :many
SELECT * FROM event_alarms WHERE event_id = ? ORDER BY id;

-- name: ListAlarmSummariesByEventIDs :many
-- The TUI shows the alarms of the expanded rows (issue #912). It needs the
-- display fields only, not the attach data.
SELECT event_id, action, trigger_value, related FROM event_alarms
WHERE event_id IN (sqlc.slice(event_ids))
ORDER BY event_id, id;

-- name: ListDistinctAlarmTriggers :many
-- The action list mirrors model.FireableAlarmAction. Keep the two in
-- lockstep. A preserved sync-only action never fires, so its trigger
-- must not size the alarm check window.
SELECT DISTINCT trigger_value FROM event_alarms
WHERE action IN ('AUDIO', 'DISPLAY', 'EMAIL')
  AND EXISTS (
    SELECT 1 FROM events r JOIN calendars c ON c.id = r.calendar_id
    WHERE r.id = event_alarms.event_id AND c.alarms_muted = 0
  );

-- name: ListFireableAlarmsByEventIDs :many
-- The action list mirrors model.FireableAlarmAction. Keep the two in
-- lockstep. The alarm check loop is the only caller, and a preserved
-- sync-only action must not reach it.
SELECT * FROM event_alarms
WHERE event_id IN (sqlc.slice(event_ids))
  AND action IN ('AUDIO', 'DISPLAY', 'EMAIL')
  AND EXISTS (
    SELECT 1 FROM events r JOIN calendars c ON c.id = r.calendar_id
    WHERE r.id = event_alarms.event_id AND c.alarms_muted = 0
  )
ORDER BY event_id, id;

-- name: DeleteAlarmsByEventID :exec
DELETE FROM event_alarms WHERE event_id = ?;

-- name: DeleteAlarmByID :exec
DELETE FROM event_alarms WHERE id = ?;

-- name: UpdateAlarmUID :exec
UPDATE event_alarms SET uid = ?, uid_unverified = 0 WHERE id = ?;

-- name: UpdateAlarmAcknowledged :exec
UPDATE event_alarms SET acknowledged = ? WHERE id = ? AND event_id = ?;

-- name: ListAlarmsWithEmptyUID :many
SELECT * FROM event_alarms WHERE uid IS NULL;

-- name: UpdateAlarmContentByID :exec
UPDATE event_alarms
SET action = ?, trigger_value = ?, description = ?, summary = ?, repeat = ?,
    duration = ?, related = ?, acknowledged = ?, attach_uri = ?, attach_fmttype = ?,
    attach_binary = ?, uid_unverified = 0
WHERE id = ? AND event_id = ?;

-- name: ListEventIDsWithAlarms :many
-- The alarm check loop uses this to find events that carry at least one
-- alarm row of any action, fireable or not. A sync-only sentinel such as
-- ACTION:NONE means the organiser turned the reminder off, so default
-- alarms must not apply (issue #815).
SELECT DISTINCT event_id FROM event_alarms
WHERE event_id IN (sqlc.slice(event_ids));

-- name: ListEventAlarmUIDsHeldByOtherEvents :many
-- Before migration 063, the store minted a UID for an alarm when an alarm
-- of another event held the UID of the file. model.PairAlarms uses this
-- set as the evidence of such a minted UID (issue #922).
SELECT DISTINCT uid FROM event_alarms
WHERE event_id <> sqlc.arg(event_id) AND uid IN (sqlc.slice(uids));

-- name: ConfirmAlarmUID :exec
-- A write that pairs the row with an alarm of the same UID confirms the
-- UID, so the mark of migration 063 goes.
UPDATE event_alarms SET uid_unverified = 0 WHERE id = ?;
