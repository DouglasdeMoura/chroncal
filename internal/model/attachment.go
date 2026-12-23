package model

// MaxInlineAttachmentBytes is the largest inline attachment, decoded.
// The import refuses a larger one, so a write path that sends a larger
// file makes an event that no device can pull back.
const MaxInlineAttachmentBytes = 1 << 20

// MaxInlineAttachmentsTotalBytes is the largest sum of the inline files of
// one item. Base64 makes the body a third larger, and the import refuses a
// body over 8 MiB, so the sum stays well under that.
const MaxInlineAttachmentsTotalBytes = 4 << 20

// InlineBytes gives the sum of the inline data of atts.
func InlineBytes(atts []Attachment) int {
	n := 0
	for _, a := range atts {
		n += len(a.Data)
	}
	return n
}

type Attachment struct {
	ID       int64
	URI      string // non-empty for URI attachments
	FmtType  string // MIME type from FMTTYPE param
	Data     []byte // non-nil for inline binary attachments
	Filename string // original filename for blob attachments
}
