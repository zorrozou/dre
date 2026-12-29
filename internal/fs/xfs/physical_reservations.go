package xfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Buffer addresses in XFS log records use 512-byte units even on a
// filesystem with a different block size.
func (d *disk) bufferTarget(parts [][]byte) (f.Span, error) {
	if len(parts) == 0 || len(parts[0]) < 20 || d.block < 512 || d.block%512 != 0 {
		return f.Span{}, f.ErrCorrupt
	}
	h := parts[0]
	n, start := uint64(le.Uint16(h[6:])), le.Uint64(h[8:])
	limit := uint64(d.blocks) * uint64(d.block/512)
	if n == 0 || n > limit || start > limit-n {
		return f.Span{}, f.ErrCorrupt
	}
	return f.Span{Offset: int64(start) * 512, Length: int64(n) * 512}, nil
}

// Absolute filesystem blocks. A deleted file's old location may have
// become a directory or a different metadata block and then become
// free again. An unused bit alone is insufficient in this case.
type physicalReservations struct{ ranges []region }

func (d *disk) rememberTargets(ctx context.Context, r logRecord) error {
	for _, parts := range r.buffers {
		if e := ctx.Err(); e != nil {
			return e
		}
		span, e := d.bufferTarget(parts)
		if e != nil {
			return e
		}
		if len(d.physMeta.ranges) >= maxReleaseEntries {
			return f.ErrBudget
		}
		d.physMeta.ranges = append(d.physMeta.ranges, region{span.Offset / d.block, (span.End()-1)/d.block + 1})
	}
	return nil
}
