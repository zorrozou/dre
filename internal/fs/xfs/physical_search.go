package xfs

import (
	"context"
	"fmt"
	"math/bits"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Limit the working set independently of the input read budget. Do
// not publish an early file before looking for competing detached
// mappings in later groups. Cursors are stable in physical slot order.
const maxSearchRecords = 1 << 18

type searchIndex struct {
	claims             []u.Observation
	groups, hits, gaps uint64
}

func (s *scanner) searchPhysical(ctx context.Context) error {
	d := s.d
	indexed := s.chunks
	s.chunks = nil
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.v4 || d.external || d.secondary || d.rtBlocks != 0 || !d.sparse ||
		!d.plainRelease || d.inodeSize != 512 || d.block != 4096 || d.inopb != 8 ||
		d.inoalign != 8 || d.agblocks%8 != 0 || d.activeTail != 0 {
		s.issues = append(s.issues, f.Finding{Check: "XFS physical search", Result: "incomplete", Reason: "requires primary V5 4096/512 aligned sparse inodes, ordinary data section, internal log and no active tail"})
		return nil
	}
	if d.physMeta != nil {
		d.physMeta.ranges = normalizeRegions(d.physMeta.ranges)
	}
	ix := searchIndex{}
	for id := range d.groups {
		if e := ctx.Err(); e != nil {
			return e
		}
		g := &d.groups[id]
		if !g.spaceOK || !g.filesOK || g.refUnknown || g.mapUnknown {
			continue
		}
		for _, r := range g.extents {
			for block := (r.first + 7) &^ 7; block <= r.end-8; block += 8 {
				if e := ctx.Err(); e != nil {
					return e
				}
				n := (uint64(id) << (d.agbits + d.inobits)) | uint64(block*d.inopb)
				first, ok := d.detachedHome(n)
				if !ok || first != int64(id)*d.agblocks+block {
					continue
				}
				ix.groups++
				if err := s.searchGroup(ctx, &ix, n, first); err != nil {
					return err
				}
			}
		}
	}
	if e := s.indexedClaims(ctx, &ix); e != nil {
		return e
	}
	reserve := func(first, end int64) error {
		if len(ix.claims) >= maxSearchRecords {
			return f.ErrBudget
		}
		ix.claims = append(ix.claims, u.Observation{Span: f.Span{Offset: first * d.block, Length: (end - first) * d.block}, Source: "XFS former metadata", Kind: u.Reserved, Confirmed: true})
		return nil
	}
	for _, first := range s.oldHomes {
		if e := reserve(first, first+8); e != nil {
			return e
		}
	}
	if d.physMeta != nil {
		for _, r := range d.physMeta.ranges {
			if e := reserve(r.first, r.end); e != nil {
				return e
			}
		}
	}
	if s.methods&(rawResidue|estimatedResidue) != 0 {
		s.chunks = indexed
	}
	var e error
	s.searchClaims, e = u.New(d.m.View.Descriptor(), ix.claims)
	if e != nil {
		return e
	}
	s.issues = append(s.issues, f.Finding{Check: "XFS physical search", Result: "incomplete", Reason: fmt.Sprintf("%d free aligned groups probed, %d possible former inode groups, %d unavailable probes or records; deletion sequence, prior contents and names cannot be inferred from free space", ix.groups, ix.hits, ix.gaps)})
	return ctx.Err()
}

// Probe two adjacent headers in each 16 KiB half so that a damaged
// lead record in both halves need not hide the whole group. A read
// gap triggers individual inspection, never synthetic zero fill.
func (s *scanner) searchGroup(ctx context.Context, ix *searchIndex, n uint64, first int64) error {
	d := s.d
	off := first * d.block
	inspect := false
	for _, rel := range []int64{0, 32} {
		b, e := d.read(ctx, off+rel*d.inodeSize, 2*d.inodeSize)
		if e != nil {
			if !isolated(e) {
				return e
			}
			ix.gaps++
			inspect = true
			break
		}
		if (u16(b, 0) == 0x494e && b[4] == 3) || (u16(b, 512) == 0x494e && b[516] == 3) {
			inspect = true
			break
		}
	}
	if !inspect {
		return nil
	}
	var slots [64]inode
	var valid [2]int
	found := false
	for i := range slots {
		num := n + uint64(i)
		pos := off + int64(i)*d.inodeSize
		raw, e := d.read(ctx, pos, d.inodeSize)
		if e != nil {
			if !isolated(e) {
				return e
			}
			ix.gaps++
			continue
		}
		if u16(raw, 0) != 0x494e || raw[4] != 3 {
			continue
		}
		if u64(raw, 152) == num {
			found = true
		}
		in, e := d.diskInode(num, pos, raw)
		if e != nil {
			continue
		}
		in.forkBlocks = u64(raw, 64)
		slots[i] = in
		valid[i/32]++
	}
	if !found {
		return nil
	}
	if len(s.oldHomes) >= maxSearchRecords {
		return f.ErrBudget
	}
	ix.hits++
	s.oldHomes = append(s.oldHomes, first)
	for i, in := range slots {
		if e := ctx.Err(); e != nil {
			return e
		}
		if in.number == 0 || in.count == 0 || in.realtime || in.format != extents {
			continue
		}
		// Include other plausible owners and directories even when
		// their own data would not be eligible for delivery.
		spans, e := d.fork(ctx, in)
		if e != nil {
			if !isolated(e) {
				return e
			}
			continue
		}
		// Data extents cannot account for more blocks than the total
		// charged to this inode. An impossible range is neither a
		// candidate nor positive evidence against its neighbours.
		if in.mode == regular {
			var blocks uint64
			for _, r := range spans {
				blocks += uint64(r.length)
			}
			if blocks > in.forkBlocks {
				s.note(in.number, "physical extent lengths exceed inode allocation count")
				continue
			}
		}
		for _, r := range spans {
			if len(ix.claims) >= maxSearchRecords {
				return f.ErrBudget
			}
			event := u.Observation{Span: f.Span{Offset: r.physical * d.block, Length: r.length * d.block}, Kind: u.Reserved, Confirmed: true, Source: "XFS historical metadata or unwritten mapping"}
			if in.mode == regular && !r.unwritten {
				event.Kind = u.Claimed
				event.Owner = owner(in)
				event.Source = "XFS competing physical inode"
				event.At = u.Stamp{Timeline: "xfs-physical", Order: 1}
			}
			ix.claims = append(ix.claims, event)
		}
		if valid[i/32] < 2 || !d.searchIdentity(in) {
			continue
		}
		if len(s.physical) >= maxSearchRecords {
			return f.ErrBudget
		}
		s.physical = append(s.physical, in.number)
	}
	return nil
}

func (d *disk) searchIdentity(in inode) bool {
	return in.number != 0 && in.number != d.root && in.number != d.rbm && in.number != d.rsum && !slices.Contains(d.quotas[:], in.number) &&
		in.mode == regular && in.format == extents && !in.realtime && in.size > 0 && in.links > 0 && in.gen != 0 && in.birth != 0 &&
		in.count > 0 && in.count <= uint64(len(in.body)/16) && in.lsn>>32 != 0 && int64(uint32(in.lsn)) < d.logblocks*(d.block/512)
}

func (s *scanner) searchedObject(in inode, pos int64, runs []f.Run) f.Object {
	key := f.Key{Volume: s.d.id, Object: strconv.FormatUint(in.number, 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Snapshot: fmt.Sprintf("physical-search-%016x", in.lsn)}
	return f.Object{Key: key, Status: f.Historical, Size: in.size, Runs: runs, RequirePartial: true, Evidence: []f.Finding{
		{Check: "XFS physical inode", Result: "corroborated", Reason: fmt.Sprintf("former inode %d at byte %d, CRC, volume and encoded address agree, neighbouring slots corroborate layout; entire group absent and free", in.number, pos)},
		{Check: "XFS physical search", Result: "inferred", Reason: fmt.Sprintf("generation %d, birth %016x, on-disk stamp %016x, size and %d extents from detached physical copy", in.gen, in.birth, in.lsn, in.count)},
		{Check: "historical ownership", Result: "unknown", Reason: "no proof of final version or original bytes; reuse followed by a later release may not have been observed"},
	}}
}

// Include valid residual mappings in still-indexed free slots even
// when only the detached records were requested. Otherwise selecting
// fewer methods could hide a competing claim.
func (s *scanner) indexedClaims(ctx context.Context, ix *searchIndex) error {
	d := s.d
	for id := range d.groups {
		g := &d.groups[id]
		if !g.spaceOK || !g.filesOK {
			continue
		}
		for _, row := range g.inodes {
			if e := ctx.Err(); e != nil {
				return e
			}
			for mask := row.free; mask != 0; mask &= mask - 1 {
				n := (uint64(id)<<(d.agbits+d.inobits) | uint64(row.first)) + uint64(bits.TrailingZeros64(mask))
				if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) || len(s.hist[n]) > 0 {
					continue
				}
				if valid, free := d.slot(n); !valid || !free {
					continue
				}
				in, e := d.inodeAt(ctx, n)
				if e != nil {
					if !isolated(e) {
						return e
					}
					ix.gaps++
					continue
				}
				runs, ok := d.staleExtents(in)
				if !ok {
					continue
				}
				for _, r := range runs {
					if len(ix.claims) >= maxSearchRecords {
						return f.ErrBudget
					}
					ix.claims = append(ix.claims, u.Observation{Span: f.Span{Offset: r.Physical, Length: r.Length}, Source: "XFS indexed residue", Kind: u.Claimed, At: u.Stamp{Timeline: "xfs-physical", Order: 1}, Owner: owner(in), Confirmed: true})
				}
			}
		}
	}
	return nil
}
