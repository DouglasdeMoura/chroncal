package calendar

import "time"

// Calendar represents a user calendar.
type Calendar struct {
	ID          int64
	Name        string
	Color       string // Hex color code (e.g., "#7C3AED")
	Description string
	CreatedAt   time.Time
	UpdatedAt   time.Time

	OwnerEmail string // Email of the calendar owner (for RSVP matching)

	DisplayOrder int64 // Sidebar sort position; lower sorts first

	// Sync fields — populated when calendar is linked to a remote account
	AccountID           int64  // 0 = local-only calendar
	RemoteURL           string // CalDAV calendar URL (href)
	CTag                string // CalDAV getctag for change detection
	SyncToken           string // CalDAV sync-token (preferred over ctag)
	LastSyncAt          string // RFC 3339 timestamp of last clean sync
	LastSyncAttemptedAt string // RFC 3339 timestamp of last sync attempt
	LastSyncError       string // Concise summary of the last sync failure
	RemoteColor         string // Last known remote calendar-color value
	ColorDirty          bool   // Local color changed and needs remote sync
	RemoteName          string // last display name returned by collection discovery
	RemoteAccess        string // "unknown", "read", "write", or "owner"
	RemoteComponents    string // comma-separated VEVENT/VTODO/VJOURNAL capabilities
	RemoteMissing       bool   // collection absent from the last complete discovery

	IsDefault bool // True when this is the default calendar

	// LocalPath is the directory of .ics files that feeds this calendar
	// (issue #809). A sync tool such as vdirsyncer or pimsync writes one
	// .ics file for each event into that directory. "chroncal ical import"
	// without a path reads every calendar that has a LocalPath. An empty
	// value means the calendar has no directory.
	LocalPath string

	// DefaultAlarms holds the per-calendar default-alarm setting
	// (issue #815). It is a comma-separated spec list
	// ("-PT15M,AUDIO:-PT5M"). A nil value inherits the global [alarms]
	// default from config. An empty string turns default alarms off for
	// this calendar.
	DefaultAlarms *string

	// AlarmsMuted suppresses all alarm notifications on this device.
	AlarmsMuted bool
}

// SyncWasClean reports whether a clean sync happened and no error followed
// it. A failed sync keeps lastSyncAt (issue #886), so a time alone does not
// tell. The CLI (last_sync_ok) and the TUI sync health use this one rule.
func SyncWasClean(lastSyncAt, lastSyncError string) bool {
	return lastSyncAt != "" && lastSyncError == ""
}
