package model

// MaxInlineAttachmentBytes is the largest inline attachment, decoded.
// The import refuses a larger one, so a write path that sends a larger
// file makes an event that no device can pull back.
const MaxInlineAttachmentBytes = 1 << 20

type Attachment struct {
	ID       int64
	URI      string // non-empty for URI attachments
	FmtType  string // MIME type from FMTTYPE param
	Data     []byte // non-nil for inline binary attachments
	Filename string // original filename for blob attachments
}
