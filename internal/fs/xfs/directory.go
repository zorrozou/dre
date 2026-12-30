package xfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/zorrozou/dre/pkg/names"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type entry struct {
	number uint64
	kind   byte
	slot   uint32 // checked live directory offset in eight-byte units
	name   string
}

func dirInfo(b []byte, wide bool) uint64 {
	if wide {
		return u64(b, 0)
	}
	return uint64(u32(b, 0))
}
func (d *disk) short(in inode) ([]entry, uint64, error) {
	if in.size < 6 || in.size > int64(len(in.body)) {
		return nil, 0, f.ErrCorrupt
	}
	b := in.body[:in.size]
	n, wide := int(b[0]), b[1] > 0
	w := 4
	if wide {
		w = 8
	}
	if len(b) < 2+w {
		return nil, 0, f.ErrCorrupt
	}
	parent := dirInfo(b[2:], wide)
	count64 := 0
	if parent > 0xffffffff {
		count64++
	}
	out := make([]entry, 0, n)
	at := 2 + w
	var last uint16
	for i := 0; i < n; i++ {
		if len(b)-at < 3 {
			return nil, 0, f.ErrCorrupt
		}
		size := int(b[at])
		off := u16(b, at+1)
		at += 3
		if size == 0 || size > len(b)-at || off <= last {
			return nil, 0, f.ErrCorrupt
		}
		last = off
		r := entry{name: string(b[at : at+size])}
		at += size
		if d.ftype {
			if at >= len(b) {
				return nil, 0, f.ErrCorrupt
			}
			r.kind = b[at]
			at++
		}
		if len(b)-at < w {
			return nil, 0, f.ErrCorrupt
		}
		r.number = dirInfo(b[at:], wide)
		at += w
		if r.number > 0xffffffff {
			count64++
		}
		out = append(out, r)
	}
	if at != len(b) || int(b[1]) != count64 {
		return nil, 0, f.ErrCorrupt
	}
	return out, parent, nil
}

// dirData accepts v3 directory data and single-block form. Freespace tags
// are skipped, never interpreted as authoritative names.
func (d *disk) dirData(b []byte, pos int64, owner uint64) ([]entry, error) {
	if len(b) < 72 || !checked(b, 4) || u64(b, 8) != uint64(pos/512) || !bytes.Equal(b[24:40], d.meta) || u64(b, 40) != owner {
		return nil, f.ErrCorrupt
	}
	end := len(b)
	switch string(b[:4]) {
	case "XDB3":
		leaves := int64(u32(b, end-8))
		if leaves > int64((end-72)/8) {
			return nil, f.ErrCorrupt
		}
		end -= 8 + int(leaves)*8
	case "XDD3":
	default:
		return nil, f.ErrCorrupt
	}
	var out []entry
	for at := 64; at < end; {
		if end-at < 8 {
			return nil, f.ErrCorrupt
		}
		n := 0
		if u16(b, at) == 0xffff {
			n = int(u16(b, at+2))
		} else {
			if end-at < 10 {
				return nil, f.ErrCorrupt
			}
			sz := int(b[at+8])
			if sz == 0 {
				return nil, f.ErrCorrupt
			}
			n = 8 + 1 + sz + 2
			if d.ftype {
				n++
			}
			n = (n + 7) &^ 7
			if n > end-at {
				return nil, f.ErrCorrupt
			}
			r := entry{number: u64(b, at), slot: uint32(at / 8), name: string(b[at+9 : at+9+sz])}
			if d.ftype {
				r.kind = b[at+9+sz]
			}
			out = append(out, r)
		}
		if n < 8 || n%8 != 0 || n > end-at || int(u16(b, at+n-2)) != at {
			return nil, f.ErrCorrupt
		}
		at += n
	}
	return out, nil
}

func (d *disk) dirEntries(ctx context.Context, in inode, parent uint64) ([]entry, error) {
	return d.entriesWithBlock(ctx, in, parent, nil)
}
func (d *disk) entriesWithBlock(ctx context.Context, in inode, parent uint64, block *v4Directory) ([]entry, error) {
	if in.format == local {
		rows, p, e := d.short(in)
		if e != nil || p != parent {
			return nil, f.ErrCorrupt
		}
		return rows, nil
	}
	if d.v4 {
		image, err := d.v4Block(ctx, in, parent, true)
		if err != nil {
			return nil, err
		}
		if block != nil {
			*block = image
		}
		return image.rows, nil
	}
	if in.size <= 0 || in.size%d.dirBlock != 0 || in.size > 64<<20 {
		return nil, f.ErrBudget
	}
	spans, e := d.fork(ctx, in)
	if e != nil {
		return nil, e
	}
	var list []entry
	var dot, up bool
	for _, span := range spans {
		start := span.logical * d.block
		if start >= in.size {
			break
		}
		if span.unwritten || start%d.dirBlock != 0 || span.length*d.block%d.dirBlock != 0 {
			return nil, f.ErrCorrupt
		}
		for j := int64(0); j < min(span.length*d.block, in.size-start); j += d.dirBlock {
			pos := span.physical*d.block + j
			for k := int64(0); k < d.dirBlock; k += d.block {
				at := (pos + k) / d.block
				group, local := &d.groups[at/d.agblocks], at%d.agblocks
				free, err := group.unused(local)
				_, ok := group.owners.matches(in.number, span.logical+(j+k)/d.block, local, local+1, false)
				if err != nil || free || !ok {
					return nil, f.ErrGap
				}
			}
			b, err := d.read(ctx, pos, d.dirBlock)
			if err != nil {
				return nil, err
			}
			rows, err := d.dirData(b, pos, in.number)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				switch r.name {
				case ".":
					if dot || r.number != in.number {
						return nil, f.ErrCorrupt
					}
					dot = true
				case "..":
					if up || r.number != parent {
						return nil, f.ErrCorrupt
					}
					up = true
				default:
					if len(list) >= 1<<18 {
						return nil, f.ErrBudget
					}
					r.slot += uint32((start + j) / 8)
					list = append(list, r)
				}
			}
		}
	}
	if !dot || !up {
		return nil, f.ErrCorrupt
	}
	return list, nil
}

func (s *scanner) link(r entry, name names.Path, parent, lsn uint64) error {
	if name.String() == "" {
		return nil
	}
	live := lsn == 0
	reason := "allocated directory with verified inode, parent and entry"
	state := f.Visible
	if live && s.d.v4 && r.slot != 0 {
		reason = fmt.Sprintf("XFS V4 block directory %d, current entry at byte %d agrees with committed directory and terminal inode", parent, 8*r.slot)
	}
	if live && s.d.detached() {
		reason = "entry in a checked surviving directory, root path unavailable"
	}
	if !live {
		reason = fmt.Sprintf("log record %016x, historical ancestors not proven", lsn)
		state = f.Deleted
	}
	for _, link := range s.links[r.number] {
		if link.Path == name.String() && link.Original == name.Original() && link.Visibility == state {
			return nil
		}
	}
	if len(s.links[r.number]) >= 1024 || s.nameCost > 64<<20 {
		return f.ErrBudget
	}
	s.nameCost += name.Cost() + len(reason) + 128
	s.links[r.number] = append(s.links[r.number], f.Named(f.Link{Parent: strconv.FormatUint(parent, 10), Visibility: state, Proven: live && !s.d.detached(), Reason: reason}, name))
	return nil
}

// Find surviving top-level directories independently, without inventing
// their names. The root number is corroborated by secondary superblocks.
// Only a validated parent field can start an unrooted traversal.
func (s *scanner) detached(ctx context.Context) ([]subdir, error) {
	d := s.d
	var list []subdir
	checked := 0
	for _, ch := range s.chunks {
		for i := uint64(0); i < 64; i++ {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			n := ch + i
			if !d.allocated(n) {
				continue
			}
			checked++
			if checked > 1<<20 {
				return nil, f.ErrBudget
			}
			in, e := d.inodeAt(ctx, n)
			if e != nil {
				if !isolated(e) {
					return nil, e
				}
				s.note(n, "unreadable surviving inode")
				continue
			}
			if in.mode != directory || in.links == 0 {
				continue
			}
			if _, e = d.dirEntries(ctx, in, d.root); e != nil {
				if !isolated(e) {
					return nil, e
				}
				continue
			}
			if len(list) >= 1<<17 {
				return nil, f.ErrBudget
			}
			list = append(list, subdir{number: n, parent: d.root})
		}
	}
	return list, nil
}

type subdir struct {
	incoming       parentEdge
	number, parent uint64
	prefix         names.Path
	depth          int
}

func (s *scanner) names(ctx context.Context) error {
	d := s.d
	queue := []subdir{{number: d.root, parent: d.root}}
	if d.parents {
		s.parentEdges = make(map[uint64][]parentEdge)
	}
	if d.detached() {
		var e error
		queue, e = s.detached(ctx)
		if e != nil {
			return e
		}
	}

	guard := f.NewWalkGuard(1 << 17)
	for len(queue) > 0 {
		if e := ctx.Err(); e != nil {
			return e
		}
		at := queue[0]
		queue = queue[1:]
		if e := guard.Visit(at.number); e != nil {
			s.note(at.number, e.Error())
			continue
		}
		if !d.allocated(at.number) {
			s.note(at.number, "unallocated directory")
			continue
		}
		in, e := d.inodeAt(ctx, at.number)
		if e != nil {
			if !isolated(e) {
				return e
			}
			s.note(at.number, e.Error())
			continue
		}
		if in.mode != directory || in.links == 0 {
			s.note(at.number, "invalid directory inode")
			continue
		}
		trusted := true
		if d.parents {
			trusted, e = d.checkParentDir(ctx, in, at.incoming)
			if e != nil {
				return e
			}
			if !trusted {
				s.note(at.number, "unconfirmed directory parent, descendant paths remain hints")
			}
		}
		var block v4Directory
		rows, e := d.entriesWithBlock(ctx, in, at.parent, &block)
		if e != nil {
			if !isolated(e) {
				return e
			}
			s.note(at.number, e.Error())
			continue
		}
		counts := map[string]int{}
		for _, r := range rows {
			counts[r.name]++
		}
		for _, r := range rows {
			name, ok := at.prefix.Child(r.name)
			if !ok || counts[r.name] != 1 || !d.allocated(r.number) {
				s.note(at.number, "unsafe, ambiguous or stale entry")
				continue
			}
			kind := r.kind
			if kind == 0 || block.offset != 0 {
				target, err := d.inodeAt(ctx, r.number)
				if err != nil {
					if !isolated(err) {
						return err
					}
					s.note(r.number, err.Error())
					continue
				}
				if block.offset != 0 && (target.links == 0 || target.mode != regular && target.mode != directory ||
					kind != 0 && (kind != 1 || target.mode != regular) && (kind != 2 || target.mode != directory)) {
					s.note(r.number, "V4 entry and terminal inode disagree")
					continue
				}
				switch target.mode {
				case directory:
					kind = 2
				case regular:
					kind = 1
				case symbolicLink:
					kind = 7
				}
			}
			switch kind {
			case 2:
				if at.depth >= 128 || len(queue) > 1<<17 {
					return f.ErrBudget
				}
				queue = append(queue, subdir{number: r.number, parent: in.number, prefix: name, depth: at.depth + 1, incoming: edgeFor(r, in, trusted)})
			case 1, 7:
				if (s.methods == linkTargets) != (kind == 7) {
					continue
				}
				start := len(s.links[r.number])
				if e = s.link(r, name, in.number, 0); e != nil {
					return e
				}
				if d.parents && len(s.links[r.number]) > start {
					s.parentEdges[r.number] = append(s.parentEdges[r.number], edgeFor(r, in, trusted))
				}
			}
		}
		if d.parents || s.methods == linkTargets {
			continue
		}
		if block.offset != 0 {
			if err := s.v4Removed(ctx, in, at.parent, at.prefix, block); err != nil {
				return err
			}
			continue
		}
		if in.count > 1 && at.parent == d.root && in.number != d.root {
			if err := s.recordLeafRetirement(ctx, in, rows, at.prefix); err != nil && !isolated(err) {
				return err
			}
		}
		// Hints from the same directory incarnation are not access grants.
		var newer []entry
		for i, old := range s.hist[in.number] {
			if old.gen != in.gen || old.birth != in.birth || old.mode != directory {
				break
			}
			entries, err := s.pastEntries(ctx, old, at.parent)
			if err != nil {
				return err
			}
			if entries == nil && old.format == extents && old.count > 1 {
				if err := s.collectLeafHints(ctx, old, at.parent, at.prefix); err != nil {
					return err
				}
			}
			afterRows := newer
			newer = entries
			if entries == nil {
				continue
			}
			upper := ^uint64(0)
			var next map[string]entry
			if i > 0 {
				after := s.hist[in.number][i-1]
				upper = after.lsn
				next = s.followingNames(old, after, afterRows)
			}
			counts := map[string]int{}
			for _, r := range entries {
				counts[r.name]++
			}
			for _, r := range entries {
				if counts[r.name] != 1 || old.format != local && r.kind != 0 && r.kind != 1 {
					continue
				}
				if r.kind == 2 {
					sub, ok := at.prefix.Child(r.name)
					if !ok {
						continue
					}
					if err := s.removedDirectory(ctx, sub, r.number, old, upper); err != nil {
						if !isolated(err) {
							return err
						}
						s.note(r.number, "removed XFS directory page or identity not proven")
					}
					continue
				}
				h := s.hist[r.number]
				if len(h) < 2 || h[0].mode != 0 || h[0].lsn <= old.lsn {
					continue
				}
				same := false
				for _, v := range h[1:] {
					if v.birth != h[0].birth || v.gen+1 != h[0].gen {
						break
					}
					if v.lsn <= old.lsn {
						same = true
						break
					}
				}
				if same {
					oldPath, ok := at.prefix.Child(r.name)
					if !ok {
						continue
					}
					n := len(s.links[r.number])
					if e = s.link(r, oldPath, in.number, old.lsn); e != nil {
						return e
					}
					if next != nil && len(s.links[r.number]) > n {
						if change := s.endedAlias(r, next, old.lsn, upper); change.Kind != "" {
							link := &s.links[r.number][n]
							link.Change = change
							link.Reason += fmt.Sprintf(", directory entry %s at %016x", change.Kind, upper)
							s.nameCost += len(change.Kind) + 64
						}
					}
				}
			}
		}
		if err := s.collectNodeUpdates(ctx, in, at.parent, at.prefix); err != nil {
			if errors.Is(err, f.ErrBudget) {
				s.nodeStopped = true
				s.note(0, "historical node update budget reached")
			} else if !isolated(err) {
				return err
			}
		}
	}
	return nil
}
