package filecheck

import (
	"context"

	bin "github.com/zorrozou/dre/internal/validate/binary"
)

// MaxZIPEntryBytes limits both individual stored records and the expanded
// output of DecodeZIPEntry. The streaming scanner has separate limits.
const MaxZIPEntryBytes = bin.MaxZIPEntryBytes

// DecodeZIPEntry returns a fresh copy of one nonempty zip-entry payload.
// The caller supplies the exact raw record and a positive expanded cap up to
// MaxZIPEntryBytes. It must keep record stable for the duration of the call.
// A truncated, unsupported or concatenated record yields no bytes. The
// returned data has a verified CRC and lengths, not an authenticated name,
// version or owner. This never opens a path or extracts nested archives.
// Compare the raw bytes to the receipt before using an external file.
func DecodeZIPEntry(ctx context.Context, record []byte, maxExpanded int64) ([]byte, error) {
	return bin.DecodeZIPEntry(ctx, record, maxExpanded)
}
