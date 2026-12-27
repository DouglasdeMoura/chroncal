-- name: ListCalendars :many
SELECT * FROM calendars ORDER BY display_order, name;

-- name: GetCalendar :one
SELECT * FROM calendars WHERE id = ?;

-- name: CreateCalendar :one
-- display_order is computed as MAX+1 (0 for the first calendar) so new
-- calendars append to the bottom of the sidebar instead of all colliding at 0.
INSERT INTO calendars (name, color, description, local_path, display_order)
VALUES (?, ?, ?, ?, (SELECT COALESCE(MAX(display_order), -1) + 1 FROM calendars))
RETURNING *;

-- name: UpdateCalendar :one
UPDATE calendars SET name = ?, color = ?, description = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = ? RETURNING *;

-- name: CountCalendars :one
SELECT COUNT(*) FROM calendars;

-- name: DeleteCalendar :exec
DELETE FROM calendars WHERE id = ?;

-- name: ListCalendarsByAccount :many
SELECT * FROM calendars WHERE account_id = ? ORDER BY display_order, name;

-- name: SetCalendarDisplayOrder :exec
UPDATE calendars SET
    display_order = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: UpdateCalendarSyncState :exec
UPDATE calendars SET
    ctag = ?,
    sync_token = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: UpdateCalendarSyncHealth :exec
-- Record one sync attempt. A NULL last_sync_at keeps the stored value: a
-- failed run keeps the time of the last good sync, and last_sync_error
-- records the failure beside it. See issue #886.
UPDATE calendars SET
    last_sync_attempted_at = sqlc.narg(last_sync_attempted_at),
    last_sync_at = COALESCE(sqlc.narg(last_sync_at), last_sync_at),
    last_sync_error = sqlc.narg(last_sync_error),
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = sqlc.arg(id);

-- name: MarkAccountTokenUnsaved :exec
-- Record a failed save of a refreshed sign-in (issue #1030). A sync error
-- stays, because it is the more important fact. See RecordTokenSave.
UPDATE calendars SET
    last_sync_error = sqlc.arg(warning),
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE account_id = sqlc.arg(account_id)
  AND (COALESCE(last_sync_error, '') = '' OR last_sync_error LIKE 'sign-in not saved: %');

-- name: ClearAccountTokenUnsaved :exec
UPDATE calendars SET
    last_sync_error = '',
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE account_id = sqlc.arg(account_id)
  AND last_sync_error LIKE 'sign-in not saved: %';

-- name: ClearCalendarSyncHealth :exec
-- A relink with another credential identity on the same account row drops
-- the sync health of the old identity (issue #886).
UPDATE calendars SET
    last_sync_at = '',
    last_sync_attempted_at = '',
    last_sync_error = '',
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: LinkCalendarToAccount :exec
-- A change of account_id, or of the collection, drops the sync health: a
-- failed sync keeps last_sync_at (issue #886), so a kept time of the old
-- link would claim a clean sync that the new link never had. The caller
-- compares the collections with calendar.CollectionKey and passes
-- same_collection. The CASE reads the old account_id of the row.
UPDATE calendars SET
    last_sync_at = CASE WHEN account_id IS sqlc.narg(account_id) AND CAST(sqlc.arg(same_collection) AS INTEGER) = 1
        THEN last_sync_at ELSE '' END,
    last_sync_attempted_at = CASE WHEN account_id IS sqlc.narg(account_id) AND CAST(sqlc.arg(same_collection) AS INTEGER) = 1
        THEN last_sync_attempted_at ELSE '' END,
    last_sync_error = CASE WHEN account_id IS sqlc.narg(account_id) AND CAST(sqlc.arg(same_collection) AS INTEGER) = 1
        THEN last_sync_error ELSE '' END,
    account_id = sqlc.narg(account_id),
    remote_url = sqlc.narg(remote_url),
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = sqlc.arg(id);

-- name: MarkCalendarColorDirty :exec
UPDATE calendars SET
    color_dirty = 1,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: UpdateCalendarColorFromSync :exec
UPDATE calendars SET
    color = ?,
    remote_color = ?,
    color_dirty = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: ClearCalendarColorDirty :exec
UPDATE calendars SET
    remote_color = ?,
    color_dirty = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: UpdateCalendarOwnerEmail :exec
UPDATE calendars SET
    owner_email = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: GetDefaultCalendar :one
SELECT * FROM calendars WHERE is_default = 1 LIMIT 1;

-- name: ClearDefaultCalendar :exec
UPDATE calendars SET
    is_default = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE is_default = 1;

-- name: SetCalendarAsDefault :exec
UPDATE calendars SET
    is_default = 1,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: CountDefaultCalendars :one
SELECT COUNT(*) FROM calendars WHERE is_default = 1;

-- name: CreateDiscoveredCalendar :one
INSERT INTO calendars (
    name, color, description, display_order,
    account_id, remote_url, remote_color,
    remote_name, remote_access, remote_components, owner_email
)
VALUES (
    ?, ?, ?, (SELECT COALESCE(MAX(display_order), -1) + 1 FROM calendars),
    ?, ?, ?,
    ?, ?, ?, ?
)
RETURNING *;

-- name: MarkAccountCalendarsMissing :exec
UPDATE calendars SET
    remote_missing = 1,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE account_id = ?;

-- name: AdoptCalendarRemoteName :exec
UPDATE calendars
SET name = ?1
WHERE id = ?2
  AND name = remote_name
  AND NOT EXISTS (
      SELECT 1
      FROM calendars AS other
      WHERE other.name = ?1
        AND other.id <> ?2
  );

-- name: UpdateCalendarDiscovery :one
UPDATE calendars SET
    color = CASE
        WHEN color_dirty = 0 AND sqlc.arg(remote_color) <> '' THEN sqlc.arg(remote_color)
        ELSE color
    END,
    remote_color = CASE
        WHEN sqlc.arg(remote_color) <> '' THEN sqlc.arg(remote_color)
        ELSE remote_color
    END,
    remote_name = sqlc.arg(remote_name),
    remote_access = sqlc.arg(remote_access),
    remote_components = sqlc.arg(remote_components),
    remote_missing = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = sqlc.arg(id)
RETURNING id;

-- name: UpdateCalendarCapabilitiesFromLink :exec
UPDATE calendars SET
    remote_access = ?,
    remote_components = ?,
    remote_missing = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: ClearRemoteLinksByAccount :exec
-- Account remove sets account_id to NULL. It keeps remote_url and remote_name
-- so a later account add can re-link the same rows. relink_pending keeps the
-- edits of that time for the relink (issue #876).
UPDATE calendars SET
    account_id = NULL,
    relink_pending = 1,
    ctag = '',
    sync_token = '',
    last_sync_at = '',
    last_sync_attempted_at = '',
    last_sync_error = '',
    remote_color = '',
    color_dirty = 0,
    remote_access = 'unknown',
    remote_components = '',
    remote_missing = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE account_id = ?;

-- name: ClearRemoteLinkByCalendar :exec
UPDATE calendars SET
    account_id = NULL,
    relink_pending = 0,
    remote_url = '',
    ctag = '',
    sync_token = '',
    last_sync_at = '',
    last_sync_attempted_at = '',
    last_sync_error = '',
    remote_color = '',
    color_dirty = 0,
    remote_name = '',
    remote_access = 'unknown',
    remote_components = '',
    remote_missing = 0,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: ClearCalendarRelinkPending :exec
-- The relink of the calendar settled its unsent changes (issue #876).
UPDATE calendars SET relink_pending = 0 WHERE id = ?;

-- name: RenameCalendar :exec
-- Changes only the name (and updated_at). Calendar migration uses this to
-- give the destination calendar a non-colliding name during the transaction
-- (the source still holds the chosen name until it is deleted in the same tx).
UPDATE calendars SET
    name = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;

-- name: UpdateCalendarDefaultAlarms :exec
UPDATE calendars SET default_alarms = ? WHERE id = ?;

-- A mute records its start. The update changes only an unmuted calendar.
-- name: MuteCalendarAlarms :execrows
UPDATE calendars SET
    alarms_muted = 1,
    alarms_muted_at = sqlc.arg(muted_at),
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = sqlc.arg(id) AND alarms_muted = 0;

-- An unmute clears the mute only when it still has the start the caller
-- read. A mute and an unmute in between then make this unmute do nothing.
-- name: UnmuteCalendarAlarms :execrows
UPDATE calendars SET
    alarms_muted = 0,
    alarms_muted_at = NULL,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = sqlc.arg(id) AND alarms_muted = 1 AND alarms_muted_at IS sqlc.arg(muted_at);

-- The quiet delivery of an unmute (issue #970). Each insert records an
-- alarm that came due during the mute as fired with no notification. The
-- caller acknowledges each occurrence but the newest of one alarm. A
-- row that exists already stays. Each insert checks again what the claim
-- statement checks, except the mute: the live event or todo, in this
-- calendar, a fireable action, and for a default alarm an event with no
-- alarm row. An alarm that a write changed in between gets no row. Keep
-- the action list in lockstep with model.FireableAlarmAction.
-- name: InsertQuietAlarmState :exec
INSERT INTO alarm_state (alarm_id, event_id, trigger_at, fired_at, acked_at)
SELECT sqlc.arg(alarm_id), sqlc.arg(event_id), sqlc.arg(trigger_at), sqlc.arg(fired_at), sqlc.arg(acked_at)
WHERE EXISTS (
    SELECT 1 FROM event_alarms a JOIN events r ON r.id = a.event_id
    WHERE a.id = sqlc.arg(alarm_id) AND r.id = sqlc.arg(event_id)
      AND a.action IN ('AUDIO','DISPLAY','EMAIL')
      AND r.calendar_id = sqlc.arg(calendar_id) AND r.deleted_at IS NULL
)
ON CONFLICT DO NOTHING;

-- name: InsertQuietTodoAlarmState :exec
INSERT INTO todo_alarm_state (alarm_id, todo_id, trigger_at, fired_at, acked_at)
SELECT sqlc.arg(alarm_id), sqlc.arg(todo_id), sqlc.arg(trigger_at), sqlc.arg(fired_at), sqlc.arg(acked_at)
WHERE EXISTS (
    SELECT 1 FROM todo_alarms a JOIN todos r ON r.id = a.todo_id
    WHERE a.id = sqlc.arg(alarm_id) AND r.id = sqlc.arg(todo_id)
      AND a.action IN ('AUDIO','DISPLAY','EMAIL')
      AND r.calendar_id = sqlc.arg(calendar_id) AND r.deleted_at IS NULL
)
ON CONFLICT DO NOTHING;

-- name: InsertQuietDefaultAlarmState :exec
INSERT INTO default_alarm_state (event_id, action, trigger_value, trigger_at, fired_at, acked_at)
SELECT sqlc.arg(event_id), sqlc.arg(action), sqlc.arg(trigger_value), sqlc.arg(trigger_at), sqlc.arg(fired_at), sqlc.arg(acked_at)
WHERE EXISTS (
    SELECT 1 FROM events r
    WHERE r.id = sqlc.arg(event_id) AND r.calendar_id = sqlc.arg(calendar_id)
      AND r.deleted_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM event_alarms ea WHERE ea.event_id = r.id)
)
ON CONFLICT DO NOTHING;

-- The unmute also delivers a snooze that ended during the mute: the row
-- becomes fired with no snooze, and it stays pending. The action filter
-- is the filter of the expired-snooze lists. Keep the action list in
-- lockstep with model.FireableAlarmAction.
-- name: DeliverEventSnoozesQuietly :exec
UPDATE alarm_state SET fired_at = sqlc.arg(fired_at), snoozed_to = NULL
WHERE acked_at IS NULL AND snoozed_to IS NOT NULL
  AND snoozed_to >= sqlc.arg(muted_at) AND snoozed_to < sqlc.arg(unmuted_at)
  AND event_id IN (SELECT id FROM events WHERE calendar_id = sqlc.arg(calendar_id))
  AND alarm_id IN (SELECT id FROM event_alarms WHERE action IN ('AUDIO','DISPLAY','EMAIL'));

-- name: DeliverDefaultSnoozesQuietly :exec
UPDATE default_alarm_state SET fired_at = sqlc.arg(fired_at), snoozed_to = NULL
WHERE acked_at IS NULL AND snoozed_to IS NOT NULL
  AND snoozed_to >= sqlc.arg(muted_at) AND snoozed_to < sqlc.arg(unmuted_at)
  AND event_id IN (SELECT id FROM events WHERE calendar_id = sqlc.arg(calendar_id));

-- name: DeliverTodoSnoozesQuietly :exec
UPDATE todo_alarm_state SET fired_at = sqlc.arg(fired_at), snoozed_to = NULL
WHERE acked_at IS NULL AND snoozed_to IS NOT NULL
  AND snoozed_to >= sqlc.arg(muted_at) AND snoozed_to < sqlc.arg(unmuted_at)
  AND todo_id IN (SELECT id FROM todos WHERE calendar_id = sqlc.arg(calendar_id))
  AND alarm_id IN (SELECT id FROM todo_alarms WHERE action IN ('AUDIO','DISPLAY','EMAIL'));

-- name: UpdateCalendarLocalPath :exec
UPDATE calendars SET
    local_path = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE id = ?;
