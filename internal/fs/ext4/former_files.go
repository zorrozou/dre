package ext4

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ver "github.com/zorrozou/dre/pkg/history"
)

// All historical state below comes from the closed log. The pre-format
// inode tables and bitmaps at their home addresses can now belong to an
// entirely different filesystem. No fallback to those addresses is safe.
type formerFiles struct {
	vol       f.Volume
	target    *extentTarget
	local     *inode
	d         *disk
	h         *history
	bytes     int64
	inspected int
	changes   map[uint64][]uint64
}

func (s *formerFiles) page(ctx context.Context, block, order uint64) ([]byte, int64, pageRecord, error) {
	rec, e := s.h.pages.At(ctx, block, ver.Stamp{Timeline: s.h.timeline, Order: order})
	if e != nil {
		return nil, 0, rec, e
	}
	if rec.State != ver.Present {
		return nil, 0, rec, f.ErrGap
	}
	s.bytes += s.d.block
	if s.bytes > 1<<30 {
		return nil, 0, rec, f.ErrBudget
	}
	b, base, e := s.h.read(ctx, rec.Value, s.d.block)
	return b, base, rec, e
}

func (s *formerFiles) bitmap(ctx context.Context, gi int64, order uint64, exact bool) ([]byte, error) {
	return s.allocationBitmap(ctx, gi, order, exact, true)
}

// Both maps must be tied to a checked group descriptor from this
// historical view. An uninitialized map never proves ownership.
func (s *formerFiles) allocationBitmap(ctx context.Context, gi int64, order uint64, exact, inodes bool) ([]byte, error) {
	d := s.d
	if gi < 0 || gi >= d.groups {
		return nil, f.ErrCorrupt
	}
	g := d.groupsData[gi]
	block, count, flag := g.blockMap, d.bpg, uint16(2)
	if inodes {
		block, count, flag = g.inodeMap, d.ipg, 1
	}
	if count <= 0 || count%8 != 0 || count > d.block*8 {
		return nil, f.ErrCorrupt
	}
	raw, _, r, e := s.page(ctx, uint64(block), order)
	if e != nil {
		return nil, e
	}
	if exact && r.Order != order {
		return nil, f.ErrGap
	}
	at := gi * d.descSize
	desc, _, _, e := s.page(ctx, uint64(d.first+1+at/d.block), order)
	if e != nil {
		return nil, e
	}
	off := at % d.block
	observed, checked := d.descriptor(gi, desc[off:off+d.descSize])
	if !checked || observed.invalid || observed.flags&flag != 0 || observed.flags&^uint16(7) != 0 || !sameLocations(g, observed) {
		return nil, f.ErrCorrupt
	}
	expected := observed.blockCRC
	if inodes {
		expected = observed.inodeCRC
	}
	bits := raw[:count/8]
	got := rawCRC(d.seed, bits)
	if d.descSize == 32 {
		got &= 0xffff
	}
	if got != expected {
		return nil, f.ErrCorrupt
	}
	return bits, nil
}

// Do not silently fall back to an earlier release if the slot changed
// again. Even a valid tag can carry an invalid internal bitmap checksum.
// Work per object is bounded by page() and restricted to these two blocks.
func (s *formerFiles) stableRelease(ctx context.Context, gi, idx, at int64, target, live, dead uint64, entry inode) error {
	mask := byte(1 << uint(idx%8))
	for _, rank := range s.changes[uint64(s.d.groupsData[gi].inodeMap)] {
		if rank <= live {
			break
		}
		if rank == dead {
			continue
		}
		bits, e := s.bitmap(ctx, gi, rank, true)
		if e != nil {
			return e
		}
		if (bits[idx/8]&mask != 0) != (rank < dead) {
			return f.ErrCorrupt
		}
	}
	for _, rank := range s.changes[target] {
		if rank <= dead {
			break
		}
		page, base, r, e := s.page(ctx, target, rank)
		if e != nil {
			return e
		}
		in, e := s.d.decodeInode(int64(entry.num), base+at, page[at:at+s.d.inodeSize])
		if e != nil || r.Order != rank || in.kind != modeFile || in.links != 0 || in.dtime != entry.dtime || !identity(entry).matches(in) ||
			in.flags != entry.flags || in.size != entry.size || entry.flags&inlineFlag != 0 && !sameInlineBody(entry, in) {
			return f.ErrCorrupt
		}
	}
	return nil
}

func (s *formerFiles) deletions(ctx context.Context, gi int64, tx jbd2.Transaction, ref jbd2.Reference, order uint64) ([]f.Object, error) {
	d := s.d
	before, e := s.bitmap(ctx, gi, order-1, false)
	if e != nil {
		return nil, e
	}
	after, e := s.bitmap(ctx, gi, order, true)
	if e != nil {
		return nil, e
	}
	prev, loc, a, e := s.page(ctx, ref.Target, order-1)
	if e != nil {
		return nil, e
	}
	now, last, b, e := s.page(ctx, ref.Target, order)
	if e != nil {
		return nil, e
	}
	if b.Order != order || b.Value != ref {
		return nil, f.ErrCorrupt
	}
	// The previous inode page may predate the last unrelated bitmap
	// change. Also require that the object was allocated at its own commit.
	active := before
	if a.Order != order-1 {
		active, e = s.bitmap(ctx, gi, a.Order, false)
		if e != nil {
			return nil, e
		}
	}
	var found []f.Object
	offset := (int64(ref.Target) - d.groupsData[gi].table) * (d.block / d.inodeSize)
	sourceTx := s.h.index.Transactions[len(s.h.index.Transactions)-int(a.Order)]
	for i := int64(0); i < d.block/d.inodeSize; i++ {
		idx := offset + i
		num := gi*d.ipg + idx + 1
		if s.target != nil && int64(s.target.num) != num {
			continue
		}
		if idx >= d.ipg || num > d.inodes {
			break
		}
		if num < d.firstInode || num == int64(d.orphanFile) {
			continue
		}
		reserved := false
		for _, n := range d.reserved {
			if int64(n) == num {
				reserved = true
				break
			}
		}
		mask := byte(1 << uint(idx%8))
		if reserved || active[idx/8]&mask == 0 || before[idx/8]&mask == 0 || after[idx/8]&mask != 0 {
			continue
		}
		at := i * d.inodeSize
		old, e := d.decodeInode(num, loc+at, prev[at:at+d.inodeSize])
		if e != nil || old.kind != modeFile || old.links == 0 || old.dtime != 0 || old.flags&(encryptedFlag|eaInodeFlag|4) != 0 {
			continue
		}
		dead, e := d.decodeInode(num, last+at, now[at:at+d.inodeSize])
		if e != nil || dead.kind != modeFile || dead.links != 0 || dead.dtime == 0 || !identity(old).matches(dead) || dead.flags&(encryptedFlag|eaInodeFlag|4) != 0 {
			continue
		}
		if t := s.target; t != nil {
			if old.gen != t.generation || old.size != t.File.Size || old.flags&(extentFlag|inlineFlag) != extentFlag {
				continue
			}
			if s.local != nil && (!identity(dead).matches(*s.local) || dead.dtime != s.local.dtime) {
				continue
			}
		}
		proof := f.Finding{Check: "previous allocation", Result: "deleted", Reason: fmt.Sprintf("inode %d generation %d, checked inode and bitmap, live transaction %d log %d at %d, deletion transaction %d log %d at %d", num, old.gen, sourceTx.Sequence, a.Value.LogBlock, loc+at, tx.Sequence, ref.LogBlock, last+at)}
		obj := f.Object{Key: f.Key{Object: strconv.FormatInt(num, 10), Volume: d.id, Generation: strconv.FormatUint(uint64(old.gen), 10), Snapshot: fmt.Sprintf("prior-jbd2-%d-%d", sourceTx.Sequence, tx.Sequence)}, Status: f.Historical, Size: old.size, Evidence: []f.Finding{proof}}
		switch old.flags & (extentFlag | inlineFlag) {
		case inlineFlag:
			if !sameInlineBody(old, dead) {
				continue
			}
			runs, e := d.mapping(ctx, old)
			if e != nil {
				if isolated(e) {
					continue
				}
				return nil, e
			}
			obj.Runs = runs
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior inline data", Result: "corroborated", Reason: "identical inline bytes in the last allocated and first released inode pages, prior home bytes unused"})
		case extentFlag:
			if old.size == 0 || dead.flags&inlineFlag != 0 {
				continue
			}
			obj.Unresolved = "prior extent content requires independent verification"
			obj.RequireDigest = true
			obj.Runs = []f.Run{{Span: f.Span{Length: old.size}, State: f.Missing, Reason: obj.Unresolved}}
		default:
			continue
		}
		if e := s.stableRelease(ctx, gi, idx, at, ref.Target, a.Order, order, dead); e != nil {
			if !isolated(e) {
				return nil, e
			}
			obj.Unresolved = "allocation or inode lifetime changed or is unverified in the remaining journal"
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "release continuity", Result: "unavailable", Reason: obj.Unresolved})
			if old.size > 0 {
				obj.Runs = []f.Run{{Span: f.Span{Length: old.size}, State: f.Missing, Reason: obj.Unresolved}}
			}
		} else {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "release continuity", Result: "checked", Reason: "no conflicting inode or bitmap update through the end of the retained history"})
			if s.target != nil {
				if err := s.verifyExtent(ctx, old, a.Order, order, &obj); err != nil {
					if !isolated(err) {
						return nil, err
					}
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "expected extent", Result: "unavailable", Reason: "invalid or incomplete historical mapping"})
				}
			}
		}
		found = append(found, obj)
	}
	return found, nil
}

func sameInlineBody(a, b inode) bool {
	if a.size != b.size || b.flags&(inlineFlag|extentFlag) != inlineFlag {
		return false
	}
	off, n, e := inline(a)
	if e != nil || a.size > 60+n {
		return false
	}
	pos, m, e := inline(b)
	if e != nil || b.size > 60+m {
		return false
	}
	first := min(a.size, 60)
	if !bytes.Equal(a.bytes[40:40+first], b.bytes[40:40+first]) {
		return false
	}
	return a.size <= 60 || bytes.Equal(a.bytes[off:off+a.size-60], b.bytes[pos:pos+a.size-60])
}

func (o *formerVolume) enumerateFormer(ctx context.Context, d *disk, h *history, list *f.ObjectList) error {
	s := &formerFiles{d: d, h: h, target: o.target, vol: o.vol}
	return s.enumerate(ctx, list)
}

func (s *formerFiles) enumerate(ctx context.Context, list *f.ObjectList) error {
	d, h := s.d, s.h
	s.changes = map[uint64][]uint64{}
	for order, tx := range h.index.Transactions {
		if e := ctx.Err(); e != nil {
			return e
		}
		rank := h.stamp(order).Order
		for _, ref := range tx.Blocks {
			s.changes[ref.Target] = append(s.changes[ref.Target], rank)
		}
		for _, no := range tx.Revoked {
			s.changes[no] = append(s.changes[no], rank)
		}
	}
	groupAt := map[int64]int64{}
	for i, g := range d.groupsData {
		groupAt[g.table] = int64(i)
	}
	width := (d.ipg*d.inodeSize + d.block - 1) / d.block
	for order, tx := range h.index.Transactions {
		if err := ctx.Err(); err != nil {
			return err
		}
		rank := h.stamp(order).Order
		if rank <= 1 {
			break
		}
		for _, ref := range tx.Blocks {
			target := int64(ref.Target)
			i := sort.Search(len(d.tables), func(i int) bool { return d.tables[i] > target }) - 1
			if i < 0 || target-d.tables[i] >= width {
				continue
			}
			if s.target != nil {
				n := int64(s.target.num) - 1
				if n/d.ipg != groupAt[d.tables[i]] || target-d.tables[i] != (n%d.ipg)*d.inodeSize/d.block {
					continue
				}
			}
			s.inspected++
			if s.inspected > 131072 {
				return f.ErrBudget
			}
			objs, e := s.deletions(ctx, groupAt[d.tables[i]], tx, ref, rank)
			if e != nil {
				if isolated(e) {
					continue
				}
				return e
			}
			for _, obj := range objs {
				if len(list.Objects) >= 4096 {
					return f.ErrBudget
				}
				obj.Evidence = append(obj.Evidence, list.Issues...)
				list.Objects = append(list.Objects, obj)
			}
		}
	}
	list.Issues = append(list.Issues, f.Finding{Check: "prior ext4 history", Result: "incomplete", Reason: fmt.Sprintf("%d inode pages inspected, %d release records, only same-lifetime committed transitions, no prior pathname authority", s.inspected, len(list.Objects))})
	return nil
}
