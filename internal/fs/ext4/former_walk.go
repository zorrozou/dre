package ext4

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Only intact, checksummed orphan metadata participates in this walk.
// The old allocation bitmaps describe neither ownership on the new
// filesystem nor the allocation state at the time of the backup.
type orphanWalk struct {
	homeLists            map[int64]bool
	tx                   *orphanCheckpoint
	listCount, seenPages int64
	d                    *disk
	claims               []u.Claim
	owners               []uint32
	blocks               int64
	// Optional readers pin the entire walk to one committed generation.
	readPage func(context.Context, int64) ([]byte, int64, error)
}

func (w *orphanWalk) claim(ctx context.Context, n uint32, block, count int64) error {
	d := w.d
	if block <= 0 || count < 1 || block > d.blocks-count {
		return f.ErrCorrupt
	}
	if len(w.claims) >= 1<<19 || count > 1<<26-w.blocks {
		return f.ErrBudget
	}
	w.blocks += count
	for i := block; i < block+count; i++ {
		if (i-block)&255 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if d.metadataBlock(i) {
			return fmt.Errorf("%w: block %d reserved by previous metadata", f.ErrCorrupt, i)
		}
	}
	w.claims = append(w.claims, u.Claim{Member: d.member.ID, Span: f.Span{Offset: block * d.block, Length: count * d.block}})
	w.owners = append(w.owners, n)
	return nil
}

func (w *orphanWalk) page(ctx context.Context, b int64) ([]byte, int64, error) {
	if b <= 0 || b >= w.d.blocks {
		return nil, 0, f.ErrCorrupt
	}
	if w.readPage != nil {
		return w.readPage(ctx, b)
	}
	off := b * w.d.block
	data, e := w.d.read(ctx, off, w.d.block)
	return data, off, e
}

func (w *orphanWalk) node(ctx context.Context, in inode, b int64) ([]byte, error) {
	if e := w.claim(ctx, in.num, b, 1); e != nil {
		return nil, e
	}
	data, _, e := w.page(ctx, b)
	return data, e
}

func (w *orphanWalk) readInode(ctx context.Context, n uint32) (inode, error) {
	d := w.d
	if int64(n) < d.firstInode || int64(n) > d.inodes {
		return inode{}, f.ErrRange
	}
	if w.readPage == nil {
		return d.inodeAt(ctx, int64(n))
	}
	i := int64(n) - 1
	if w.tx != nil {
		if err := w.tx.checkGroup(ctx, d, i/d.ipg); err != nil {
			return inode{}, err
		}
	}
	row := d.groupsData[i/d.ipg]
	off := i % d.ipg * d.inodeSize
	b, loc, e := w.page(ctx, row.table+off/d.block)
	if e != nil {
		return inode{}, e
	}
	at := off % d.block
	if row.invalid || int64(len(b)) != d.block || at+d.inodeSize > d.block {
		return inode{}, f.ErrCorrupt
	}
	return d.decodeInode(int64(n), loc+at, b[at:at+d.inodeSize])
}

// The block count includes all index nodes and preallocation. Do not infer
// holes from a broken tree, an external xattr or a transformed inode.
func (w *orphanWalk) mapping(ctx context.Context, in inode) ([]f.Run, error) {
	d := w.d
	if in.kind != modeFile || in.dtime != 0 || in.size < 0 || in.size > 1<<50 || in.flags&(eaInodeFlag|encryptedFlag|4|0x40000|0x100000) != 0 ||
		u32(in.bytes, 104) != 0 || u16(in.bytes, 118) != 0 || u16(in.bytes, 128) < 4 {
		return nil, f.ErrCorrupt
	}
	sectors := int64(u32(in.bytes, 28)) | int64(u16(in.bytes, 116))<<32
	if in.flags&inlineFlag != 0 {
		if sectors != 0 || in.flags&extentFlag != 0 {
			return nil, f.ErrCorrupt
		}
		if _, _, e := inline(in); e != nil {
			return nil, e
		}
		return d.mapping(ctx, in)
	}
	if in.flags&extentFlag == 0 {
		if in.size == 0 && sectors == 0 && bytes.Equal(in.bytes[40:100], make([]byte, 60)) {
			return nil, nil
		}
		return nil, f.ErrCorrupt
	}
	root := in.bytes[40:100]
	if u16(root, 4) != 4 || in.size == 0 && u16(root, 2) != 0 {
		return nil, f.ErrCorrupt
	}
	start := w.blocks
	m := mapper{former: w, d: d, in: in, ctx: ctx, seen: f.NewWalkGuard(65536)}
	if e := m.extents(root, int(u16(root, 6)), 0, 1<<32, false); e != nil {
		return nil, e
	}
	if (w.blocks-start)*(d.block/512) != sectors {
		return nil, fmt.Errorf("%w: unexpected prior inode block count", f.ErrCorrupt)
	}
	if e := m.hole(in.size); e != nil {
		return nil, e
	}
	return m.finishRuns()
}

func (w *orphanWalk) conflicts(ctx context.Context) (map[uint32]string, error) {
	m := w.d.member
	overlaps, e := u.FindOverlaps(ctx, []f.Slot{{ID: m.ID, Role: m.Role, Size: m.Size}}, w.claims)
	if e != nil {
		return nil, e
	}
	marked := make(map[uint32]string)
	for _, x := range overlaps {
		n, other := w.owners[x.Index], w.owners[x.Other]
		if n == w.d.orphanFile && other == n {
			return nil, fmt.Errorf("%w: duplicate list allocation", f.ErrCorrupt)
		}
		if n != w.d.orphanFile && marked[n] == "" {
			marked[n] = fmt.Sprintf("overlap with inode %d at member byte %d", other, x.Offset)
		}
	}
	return marked, nil
}

type orphanEntry struct {
	n     uint32
	where string
}

func (w *orphanWalk) members(ctx context.Context) ([]orphanEntry, error) {
	d := w.d
	in, e := w.readInode(ctx, d.orphanFile)
	if e != nil {
		return nil, e
	}
	if in.kind != modeFile || in.links != 1 || in.flags&extentFlag == 0 || in.size <= 0 || in.size%d.block != 0 || in.size > 64<<20 {
		return nil, fmt.Errorf("%w: previous orphan list geometry", f.ErrCorrupt)
	}
	runs, e := w.mapping(ctx, in)
	if e != nil {
		return nil, e
	}
	w.listCount = in.size / d.block
	entries := make(map[uint32]string)
	for _, r := range runs {
		if r.State != f.Data || r.Length%d.block != 0 || r.Physical%d.block != 0 {
			return nil, f.ErrCorrupt
		}
		for j := int64(0); j < r.Length; j += d.block {
			block := (r.Physical + j) / d.block
			if w.tx != nil {
				if _, exists := w.tx.refs[uint64(block)]; !exists {
					continue
				}
			}
			b, loc, e := w.page(ctx, block)
			if e != nil {
				return nil, e
			}
			if e = d.checkOrphanPage(in, block, b); e != nil {
				return nil, e
			}
			w.seenPages++
			if w.homeLists != nil {
				w.homeLists[block] = true
			}
			for pos := 0; pos < len(b)-8; pos += 4 {
				n := u32(b, pos)
				if n == 0 {
					continue
				}
				if len(entries) >= maxOrphans {
					return nil, f.ErrBudget
				}
				if _, seen := entries[n]; seen || int64(n) < d.firstInode || int64(n) > d.inodes || slices.Contains(d.reserved, n) {
					return nil, fmt.Errorf("%w: duplicate, reserved or invalid member %d", f.ErrCorrupt, n)
				}
				entries[n] = fmt.Sprintf("%s at member offset %d", orphanLocation(in.num, block, pos), loc+int64(pos))
			}
		}
	}
	if w.seenPages == 0 {
		return nil, fmt.Errorf("%w: no listed page in latest transaction", f.ErrGap)
	}
	out := make([]orphanEntry, 0, len(entries))
	for _, n := range slices.Sorted(maps.Keys(entries)) {
		out = append(out, orphanEntry{n, entries[n]})
	}
	return out, nil
}
