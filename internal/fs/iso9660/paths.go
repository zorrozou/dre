package iso9660

import (
	"context"
	"encoding/binary"
	"slices"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type entry struct {
	label      string // identifier as stored in the path table
	at, parent int64  // physical byte positions, not directory numbers
}

func decodePaths(ctx context.Context, data []byte, order binary.ByteOrder, d media.Descriptor) ([]entry, error) {
	var out []entry
	used := f.NewWalkGuard(65535)
	for len(data) > 0 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if len(data) < 10 || data[0] == 0 || data[1] != 0 {
			return nil, f.ErrCorrupt
		}
		n := int(data[0])
		size := 8 + n + n%2
		if size > len(data) || n%2 != 0 && data[size-1] != 0 {
			return nil, f.ErrCorrupt
		}
		off := int64(order.Uint32(data[2:])) * block
		number := int(order.Uint16(data[6:]))
		if number < 1 || off >= d.Size || off < media.Primary+2*block {
			return nil, f.ErrCorrupt
		}
		if e := used.Visit(uint64(off)); e != nil {
			return nil, e
		}
		x := entry{label: string(data[8 : 8+n]), at: off, parent: off}
		if len(out) == 0 {
			if number != 1 || x.label != "\x00" || x.at != d.Root {
				return nil, f.ErrCorrupt
			}
		} else {
			if number > len(out) || x.label == "\x00" || x.label == "\x01" || d.Joliet && n%2 != 0 {
				return nil, f.ErrCorrupt
			}
			x.parent = out[number-1].at
		}
		out = append(out, x)
		data = data[size:]
	}
	if len(out) == 0 {
		return nil, f.ErrCorrupt
	}
	return out, nil
}

// Use two independent tables. A scan must also find each directory at
// the recorded parent and address, not just recover its name from a table.
func (t *tree) paths(ctx context.Context) ([]entry, error) {
	d := t.desc
	if d.Paths > 8<<20 {
		return nil, f.ErrBudget
	}
	left, e := t.read(ctx, d.Little, d.Paths)
	if e != nil {
		return nil, e
	}
	right, e := t.read(ctx, d.Big, d.Paths)
	if e != nil {
		return nil, e
	}
	a, e := decodePaths(ctx, left, binary.LittleEndian, d)
	if e != nil {
		return nil, e
	}
	b, e := decodePaths(ctx, right, binary.BigEndian, d)
	if e != nil {
		return nil, e
	}
	if !slices.Equal(a, b) {
		return nil, f.ErrCorrupt
	}
	return a, nil
}

func (t *tree) otherStarts(ctx context.Context, d media.Descriptor) ([]int64, error) {
	if d.Paths > 8<<20 {
		return nil, f.ErrBudget
	}
	starts := []int64{d.Root}
	seen := map[int64]bool{d.Root: true}
	for _, alt := range []struct {
		at     int64
		endian binary.ByteOrder
	}{{d.Little, binary.LittleEndian}, {d.Big, binary.BigEndian}} {
		b, e := t.read(ctx, alt.at, d.Paths)
		if e != nil {
			if !damaged(e) {
				return nil, e
			}
			t.note(t.mode, alt.at, "other tree path table unavailable")
			continue
		}
		rows, e := decodePaths(ctx, b, alt.endian, d)
		if e != nil {
			if !damaged(e) {
				return nil, e
			}
			t.note(t.mode, alt.at, "other tree path table inconsistent")
			continue
		}
		for _, x := range rows {
			if !seen[x.at] {
				starts = append(starts, x.at)
				seen[x.at] = true
			}
		}
	}
	return starts, nil
}
