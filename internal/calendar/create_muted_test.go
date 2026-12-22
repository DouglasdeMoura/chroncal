package calendar

import (
	"context"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/testutil"
	"github.com/stretchr/testify/require"
)

// CreateMuted writes the calendar and the mute in one transaction. A failed
// mute leaves no calendar behind, so a second try does not hit a duplicate.
func TestCreateMutedIsAtomic(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)

	cal, err := svc.CreateMuted(ctx, "Holidays", "#123456", "")
	require.NoError(t, err)
	require.True(t, cal.AlarmsMuted)
	stored, err := q.GetCalendar(ctx, cal.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, stored.AlarmsMuted)
	require.NotNil(t, stored.AlarmsMutedAt)

	_, err = db.ExecContext(ctx, `CREATE TRIGGER fail_mute BEFORE UPDATE OF alarms_muted ON calendars
BEGIN SELECT RAISE(ABORT, 'mute failed'); END`)
	require.NoError(t, err)
	before, err := q.CountCalendars(ctx)
	require.NoError(t, err)
	_, err = svc.CreateMuted(ctx, "Chores", "#123456", "")
	require.ErrorContains(t, err, "mute failed")
	after, err := q.CountCalendars(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after, "a failed mute creates nothing")
}
