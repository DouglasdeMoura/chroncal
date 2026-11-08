-- +goose Up
-- meeting_note holds the Notion Calendar meeting note link for an event.
-- The TUI "Add meeting note" action stores a URL here. Export emits it as
-- X-CHRONCAL-MEETING-NOTE; import reads that property back.
ALTER TABLE events ADD COLUMN meeting_note TEXT;

-- +goose Down
ALTER TABLE events DROP COLUMN meeting_note;
