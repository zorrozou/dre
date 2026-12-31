package xfs

import (
	"bytes"
	"context"
	"math"
	"math/bits"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const v4MaxLevels = 12

// A V4 page has no location stamp or CRC. In addition to checking its
// parent, follow the in-order sibling chain at *every* level. No recorded
// range becomes usable until the whole tree and its counters agree.
func (d *disk) walkV4(ctx context.Context, id int64, root, levels uint32, magic string,
	add func([]byte) error) (int, error) {
	if levels < 1 || levels > v4MaxLevels || d.block < 512 || add == nil {
		return 0, f.ErrCorrupt
	}
	key, rec := 8, 8
	switch magic {
	case "ABTB", "ABTC":
	case "IABT":
		key, rec = 4, 16
	default:
		return 0, f.ErrCorrupt
	}
	const none = math.MaxUint32
	type link struct{ last, next uint32 }
	var links [v4MaxLevels]link
	guard := f.NewWalkGuard(1 << 17)
	a := &d.groups[id]
	size := d.agSize(id)
	start := (4*d.sector + d.block - 1) / d.block
	blocks := 0
	var walk func(uint32, int, []byte) error
	walk = func(k uint32, level int, low []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if k == 0 || int64(k) < start || int64(k) >= size {
			return f.ErrCorrupt
		}
		if e := guard.Visit(uint64(k)); e != nil {
			return e
		}
		if d.logstart/d.agblocks == id {
			pos := id*d.agblocks + int64(k)
			if pos >= d.logstart && pos < d.logstart+d.logblocks {
				return f.ErrCorrupt
			}
		}
		b, e := d.read(ctx, (id*d.agblocks+int64(k))*d.block, d.block)
		if e != nil {
			return e
		}
		if string(b[:4]) != magic || int(u16(b, 4)) != level {
			return f.ErrCorrupt
		}
		l := &links[level]
		left, right := u32(b, 8), u32(b, 12)
		if l.last == 0 {
			if left != none {
				return f.ErrCorrupt
			}
		} else if left != l.last || l.next != k {
			return f.ErrCorrupt
		}
		l.last, l.next = k, right
		blocks++
		a.noteTree(int64(k))
		count := int(u16(b, 6))
		width := rec
		if level > 0 {
			width = key + 4
		}
		cap := (len(b) - 16) / width
		if count > cap || (level > 0 && count == 0) {
			return f.ErrCorrupt
		}
		if low != nil {
			// The parent stores the first key, not a byte offset. A
			// non-root child must have enough entries to justify a split.
			if count == 0 || count < cap/2 || !bytes.Equal(low, b[16:16+key]) {
				return f.ErrCorrupt
			}
		}
		if level == 0 {
			for j := 0; j < count; j++ {
				at := 16 + j*rec
				if err := add(b[at : at+rec]); err != nil {
					return err
				}
			}
			return nil
		}
		// The pointer array follows the full key capacity on disk.
		base := 16 + cap*key
		for j := 0; j < count; j++ {
			at := 16 + j*key
			if err := walk(u32(b, base+j*4), level-1, b[at:at+key]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root, int(levels)-1, nil); err != nil {
		return 0, err
	}
	for _, l := range links[:levels] {
		if l.last == 0 || l.next != none {
			return 0, f.ErrCorrupt
		}
	}
	return blocks, nil
}

// Visit ABTB in start order, then require ABTC to give the same set
// in (length, start) order. The two trees need not split at the same
// records. Count non-root pages in both trees, not in the inode index.
func (d *disk) v4Free(ctx context.Context, id int64, h []byte) error {
	a := &d.groups[id]
	var rows []region
	var free int64
	size := d.agSize(id)
	n, e := d.walkV4(ctx, id, u32(h, 16), u32(h, 28), "ABTB", func(rec []byte) error {
		start, length := int64(u32(rec, 0)), int64(u32(rec, 4))
		if start == 0 || length == 0 || length > size-start || len(rows) > 0 && start < rows[len(rows)-1].end {
			return f.ErrCorrupt
		}
		if len(rows) >= 1<<20 {
			return f.ErrBudget
		}
		rows = append(rows, region{start, start + length})
		free += length
		return nil
	})
	if e != nil {
		return e
	}
	if free != int64(u32(h, 52)) {
		return f.ErrCorrupt
	}
	want := slices.Clone(rows)
	slices.SortFunc(want, byLength)
	var longest int64
	j := 0
	m, e := d.walkV4(ctx, id, u32(h, 20), u32(h, 32), "ABTC", func(rec []byte) error {
		if j >= len(want) {
			return f.ErrCorrupt
		}
		r := want[j]
		j++
		longest = r.end - r.first
		if int64(u32(rec, 0)) != r.first || int64(u32(rec, 4)) != longest {
			return f.ErrCorrupt
		}
		return nil
	})
	if e != nil {
		return e
	}
	if j != len(want) || longest != int64(u32(h, 56)) {
		return f.ErrCorrupt
	}
	expected := 0
	if d.v4Lazy {
		expected = n + m - 2
	}
	if uint32(expected) != u32(h, 60) {
		return f.ErrCorrupt
	}
	a.flFirst, a.flLast, a.flCount = int64(u32(h, 40)), int64(u32(h, 44)), int64(u32(h, 48))
	a.v4Reclaim = uint32(expected)
	a.extents, a.spaceOK = rows, true
	return nil
}

func (d *disk) v4Inodes(ctx context.Context, id int64, h []byte) error {
	if d.sparse || d.inopb < 1 {
		return f.ErrCorrupt
	}
	a := &d.groups[id]
	var rows []chunk
	var free int64
	limit := d.agSize(id) * d.inopb
	_, e := d.walkV4(ctx, id, u32(h, 20), u32(h, 24), "IABT", func(rec []byte) error {
		first := u32(rec, 0)
		if !d.chunkStart(first) || int64(first)+64 > limit ||
			len(rows) > 0 && int64(first) < int64(rows[len(rows)-1].first)+64 {
			return f.ErrCorrupt
		}
		mask := u64(rec, 8)
		n := bits.OnesCount64(mask)
		if uint32(n) != u32(rec, 4) {
			return f.ErrCorrupt
		}
		if len(rows) >= 1<<18 {
			return f.ErrBudget
		}
		rows = append(rows, chunk{first: first, free: mask})
		free += int64(n)
		return nil
	})
	if e != nil {
		return e
	}
	if int64(len(rows))*64 != int64(u32(h, 16)) || free != int64(u32(h, 28)) {
		return f.ErrCorrupt
	}
	if d.v4OwnerSB != nil {
		for off := 40; off < 296; off += 4 {
			if u32(h, off) != math.MaxUint32 {
				return f.ErrCorrupt
			}
		}
	}
	a.inodes, a.filesOK = rows, true
	return nil
}
