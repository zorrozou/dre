package xfs

import (
	"bytes"
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	txStart      byte = 0x01
	txCommit     byte = 0x02
	txMore       byte = 0x04
	txPrevious   byte = 0x08
	txEnd        byte = 0x10
	maxLogFrames      = 128
	maxLogOps         = 65536
	maxLogBytes       = 4 << 20
)

// A frame is one fully checked physical record. The normal log walker
// visits frames backwards. Keep their operation boundaries until both
// the start and commit of one non-interleaved transaction are present.
type logOperation struct {
	flags byte
	data  []byte
}
type logFrame struct {
	logRecord
	tx       uint32
	ops      []logOperation
	used     int
	trailing int
}

type logAssembly struct {
	reverse   []logFrame
	ops, used int
}

func (a *logAssembly) unfinished() bool { return len(a.reverse) != 0 }

func (a *logAssembly) accept(ctx context.Context, d *disk, frame logFrame) (logRecord, bool, error) {
	var no logRecord
	if e := ctx.Err(); e != nil {
		return no, false, e
	}
	if frame.unmount {
		if a.unfinished() {
			return no, false, f.ErrGap
		}
		return frame.logRecord, true, nil
	}
	if len(frame.ops) == 0 {
		return no, false, f.ErrCorrupt
	}
	first := frame.ops[0].flags
	last := frame.ops[len(frame.ops)-1].flags
	if !a.unfinished() {
		if last != txCommit {
			return no, false, f.ErrGap
		}
	} else {
		next := a.reverse[len(a.reverse)-1]
		if last == txCommit || frame.tx != next.tx || next.previous != frame.sector || frame.lsn >= next.lsn || frame.lsn>>32 != next.lsn>>32 ||
			uint64(frame.sector)+uint64(frame.length) != uint64(next.sector) {
			return no, false, f.ErrCorrupt
		}
		if frame.used != 32768-512 || frame.trailing < 0 || frame.trailing > 12 || last&txMore != 0 && frame.trailing != 0 {
			return no, false, f.ErrGap
		}
		// Exactly one operation header may fit with no room for its
		// data. Only bridge two whole regions here. The tail is outside
		// the declared operations, even if it resembles another header.
		if frame.trailing == 12 && (last != 0 && last != txPrevious|txEnd ||
			len(frame.ops[len(frame.ops)-1].data) == 0 || next.ops[0].flags != 0 || len(next.ops[0].data) == 0) {
			return no, false, f.ErrGap
		}
		if (last&txMore != 0) != (next.ops[0].flags&txPrevious != 0) {
			return no, false, f.ErrGap
		}
	}
	// Do not widen the legacy or unclean external-log interpretation.
	if (first != txStart || a.unfinished()) && (d.v4 || d.external || d.secondary) {
		return no, false, f.ErrGap
	}
	if len(a.reverse) >= maxLogFrames || len(frame.ops) > maxLogOps-a.ops || frame.used < 0 || frame.used > maxLogBytes-a.used {
		return no, false, f.ErrBudget
	}
	a.reverse = append(a.reverse, frame)
	a.used += frame.used
	a.ops += len(frame.ops)
	if first != txStart {
		return no, false, nil
	}
	defer func() { *a = logAssembly{} }()
	regions, e := a.regions(ctx)
	if e != nil {
		return no, false, e
	}
	if len(regions) == 0 {
		return no, false, f.ErrCorrupt
	}
	if len(a.reverse) > 1 && (len(regions[0]) != 16 || len(regions) < 2 || le.Uint32(regions[0][12:]) != uint32(len(regions)-1)) {
		return no, false, f.ErrCorrupt
	}
	// Inode LSNs refer to the first record, even when the commit lies
	// in a later one. Directory and allocation consumers advance once.
	out, e := d.logItems(frame.logRecord, frame.tx, regions)
	if e != nil {
		return no, false, e
	}
	if len(a.reverse) > 1 {
		for i := range out.inodes {
			out.inodes[i].frames = uint16(len(a.reverse))
		}
	}
	return out, true, nil
}

func (a *logAssembly) regions(ctx context.Context) ([][]byte, error) {
	var regions [][]byte
	var partial []byte
	open := false
	for i := len(a.reverse) - 1; i >= 0; i-- {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		x := a.reverse[i]
		for j, op := range x.ops {
			initial := i == len(a.reverse)-1 && j == 0
			final := i == 0 && j == len(x.ops)-1
			if initial || final {
				if open || len(op.data) != 0 || initial && op.flags != txStart || final && op.flags != txCommit {
					return nil, f.ErrCorrupt
				}
				continue
			}
			switch op.flags {
			case 0:
				if open {
					return nil, f.ErrGap
				}
				regions = append(regions, op.data)
			case txMore:
				if open || j != len(x.ops)-1 {
					return nil, f.ErrCorrupt
				}
				partial = bytes.Clone(op.data)
				open = true
			case txPrevious | txMore, txPrevious | txEnd:
				if !open || j != 0 || len(op.data) == 0 || op.flags&txMore != 0 && len(x.ops) != 1 {
					return nil, f.ErrGap
				}
				partial = append(partial, op.data...)
				if op.flags&txEnd != 0 {
					regions = append(regions, partial)
					partial = nil
					open = false
				}
			default:
				return nil, f.ErrCorrupt
			}
		}
	}
	if open {
		return nil, f.ErrGap
	}
	return regions, nil
}

func (d *disk) parseLog(h, data []byte, sector uint32) (logRecord, error) {
	x, e := d.logFrame(h, data, sector)
	if e != nil {
		return logRecord{}, e
	}
	var a logAssembly
	out, ready, e := a.accept(context.Background(), d, x)
	if e != nil {
		return logRecord{}, e
	}
	if !ready {
		return logRecord{}, f.ErrGap
	}
	return out, nil
}
