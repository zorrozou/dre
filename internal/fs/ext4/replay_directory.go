package ext4

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// A revoke prevents replay of a page. It does not erase an authenticated
// directory entry observed while its owner and the child were live.
// Bind names to a specific commit, never to the current directory tree.
type nameAt struct {
	number uint32
	order  int
}

func (r *replayState) directoryHints(ctx context.Context, s *scanner) error {
	h := r.h
	if len(h.revoked) == 0 {
		return nil
	}
	if e := h.buildPages(ctx, s.d.id); e != nil {
		return e
	}
	reader := &formerFiles{h: h, d: s.d}
	hints := map[nameAt][]f.Link{}
	total, entries := 0, 0
	for pos, tx := range h.index.Transactions[:r.log.Pending] {
		for _, block := range tx.Revoked {
			if e := ctx.Err(); e != nil {
				return e
			}
			changes := h.byBlock[block]
			if len(changes) == 0 || h.revoked[block] != pos || changes[0].order <= pos || changes[0].order >= r.log.Pending {
				continue
			}
			at := changes[0].order
			links, e := reader.deletedDirectory(ctx, block, at, pos)
			if e != nil {
				if isolated(e) {
					continue
				}
				return e
			}
			for _, x := range links {
				total += len(x.name)
				entries++
				if entries > 65536 || total > 4<<20 {
					h.nameLimit = true
					return nil
				}
				k := nameAt{x.num, at}
				path, ok := (names.Path{}).Child(x.name)
				if !ok || len(hints[k]) >= 1024 {
					continue
				}
				why := fmt.Sprintf("former directory %d at block %d in transaction %d, revoked in %d, basename only", x.parent, block, h.index.Transactions[at].Sequence, tx.Sequence)
				hints[k] = append(hints[k], f.Named(f.Link{Parent: strconv.FormatUint(uint64(x.parent), 10), Visibility: f.Deleted, Reason: why}, path))
			}
		}
	}
	h.retired = hints
	return nil
}

type deletedEntry struct {
	num, parent uint32
	name        string
}

func (s *formerFiles) deletedDirectory(ctx context.Context, block uint64, at, revoke int) ([]deletedEntry, error) {
	h, d := s.h, s.d
	when := h.stamp(at).Order
	page, _, rec, e := s.page(ctx, block, when)
	if e != nil {
		return nil, e
	}
	if rec.Order != when || !d.filetype {
		return nil, nil
	}
	num, n, name, ok := d.entry(page)
	if !ok || n != 12 || name != "." || page[7] != 2 || int64(num) < d.firstInode || int64(num) > d.inodes {
		return nil, nil
	}
	parent, k, name, ok := d.entry(page[n:])
	if !ok || k != 12 || name != ".." || page[n+7] != 2 || parent != 2 {
		return nil, nil
	}
	gi, idx := (int64(num)-1)/d.ipg, (int64(num)-1)%d.ipg
	g := d.groupsData[gi]
	if g.invalid {
		return nil, nil
	}
	target := uint64(g.table + idx*d.inodeSize/d.block)
	off := idx * d.inodeSize % d.block
	get := func(rank uint64) (inode, error) {
		b, base, rr, e := s.page(ctx, target, rank)
		if e != nil {
			return inode{}, e
		}
		if rr.Order != rank {
			return inode{}, f.ErrGap
		}
		return d.decodeInode(int64(num), base+off, b[off:off+d.inodeSize])
	}
	old, e := get(when)
	if e != nil {
		return nil, e
	}
	if old.kind != modeDir || old.links < 2 || old.dtime != 0 || old.size != d.block || old.flags&(extentFlag|encryptedFlag|inlineFlag|0x1000|4) != extentFlag {
		return nil, nil
	}
	b := old.bytes
	if u16(b, 40) != 0xf30a || u16(b, 42) != 1 || u16(b, 44) != 4 || u16(b, 46) != 0 || u32(b, 52) != 0 || u16(b, 56) != 1 || uint64(u16(b, 58))<<32|uint64(u32(b, 60)) != block {
		return nil, nil
	}
	deadAt := h.stamp(revoke).Order
	deleted, e := get(deadAt)
	if e != nil {
		return nil, e
	}
	if deleted.kind != modeDir || deleted.links != 0 || deleted.dtime == 0 || !identity(old).matches(deleted) {
		return nil, nil
	}
	current, e := d.inodeAt(ctx, int64(num))
	if e != nil {
		return nil, e
	}
	if current.kind != modeDir || current.links != 0 || current.dtime != deleted.dtime || !identity(old).matches(current) {
		return nil, nil
	}
	used, e := d.allocation(ctx, gi, idx, true)
	if e != nil || used {
		return nil, e
	}
	live, e := s.bitmap(ctx, gi, when, false)
	if e != nil {
		return nil, e
	}
	free, e := s.bitmap(ctx, gi, deadAt, true)
	if e != nil {
		return nil, e
	}
	mask := byte(1) << uint(idx%8)
	if live[idx/8]&mask == 0 || free[idx/8]&mask != 0 {
		return nil, nil
	}
	end := len(page) - 12
	if u32(page, end) != 0 || u16(page, end+4) != 12 || u16(page, end+6) != 0xde00 || rawCRC(old.seed, page[:end]) != u32(page, end+8) {
		return nil, nil
	}
	var out []deletedEntry
	usedNames := map[string]bool{}
	for i := n + k; i < end; {
		ino, width, leaf, valid := d.entry(page[i:end])
		if !valid {
			return nil, nil
		}
		if ino != 0 {
			if int64(ino) > d.inodes || leaf == "" || leaf == "." || leaf == ".." || usedNames[leaf] {
				return nil, nil
			}
			usedNames[leaf] = true
			if page[i+7] == 1 && int64(ino) >= d.firstInode && ino != num {
				out = append(out, deletedEntry{ino, num, leaf})
			}
		}
		i += width
	}
	return out, nil
}
