package ext4

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/fast"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ver "github.com/zorrozou/dre/pkg/history"
)

// Resolve the ordinary tree and all intervening sealed edits at block
// granularity. A retained partial last block can grow in a later seal.
// Only the final output is clipped to the exact recorded byte length.
func (x *fastScan) earlierExtents(ctx context.Context, p *fastFile, obj f.Object, targeted bool) (f.Object, error) {
	d := x.s.d
	b := d.block
	base := p.base
	if base.size > 1<<23*b || len(p.versions) > 1024 {
		return f.Object{}, f.ErrBudget
	}
	base.size = roundFC(base.size, b)
	if e := x.checkBaseLeaf(ctx, base); e != nil {
		return f.Object{}, e
	}
	old, e := d.mapping(ctx, base)
	if e != nil {
		return f.Object{}, e
	}
	if e = fastShape(base, old, b); e != nil {
		return f.Object{}, fmt.Errorf("ordinary extent tree: %w", e)
	}
	current := old
	prev := base.size
	var work int
	for seq, v := range p.versions {
		if e := ctx.Err(); e != nil {
			return f.Object{}, e
		}
		work += len(current) + len(v.tags)
		if work > 1<<20 || v.in.size > 1<<23*b {
			return f.Object{}, f.ErrBudget
		}
		next := roundFC(v.in.size, b)
		writes, e := x.operations(ctx, old, prev, next, v.tags)
		if e != nil {
			return f.Object{}, fmt.Errorf("edit %d: %w", seq, e)
		}
		current, e = fastMerge(ctx, obj.Key, current, writes, prev, next)
		if e != nil {
			return f.Object{}, e
		}
		if e = fastShape(v.in, current, b); e != nil {
			return f.Object{}, fmt.Errorf("updated extent tree %d: %w", seq, e)
		}
		if e = x.checkNextLeaf(ctx, base, v.in, current); e != nil {
			return f.Object{}, e
		}
		prev = next
	}
	// A subsequent declaration, even from a file which has not been
	// deleted, excludes the same physical bytes from ordinary delivery.
	reused := false
	for _, run := range current {
		if run.State != f.Data {
			continue
		}
		work += len(x.claims)
		if work > 1<<23 {
			return f.Object{}, f.ErrBudget
		}
		for _, claim := range x.claims {
			if claim.owner == p {
				continue
			}
			if claim.start*b < run.Physical+run.Length && run.Physical < claim.end*b {
				reused = true
				break
			}
		}
	}
	if reused {
		if !targeted {
			return f.Object{}, fmt.Errorf("later range reservation: %w", f.ErrCorrupt)
		}
		obj.RequireDigest = true
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "later fast-commit reservation", Result: "conflict", Reason: "only an independent whole-file digest may admit these bytes"})
	}
	if len(current) > 0 {
		last := &current[len(current)-1]
		if last.Offset >= obj.Size || last.End() < obj.Size {
			return f.Object{}, f.ErrCorrupt
		}
		last.Length = obj.Size - last.Offset
	}
	obj.Runs = current
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "fast-commit ranges", Result: "checked", Reason: fmt.Sprintf("%d authenticated range edits, root depth %d to %d, %d logical bytes", len(p.edits), u16(p.base.bytes, 46), u16(p.latest.bytes, 46), obj.Size)}, f.Finding{Check: "extent content", Result: "unverified", Reason: "journal authenticates the mapping, data bytes require an independent digest"})
	return obj, nil
}

func roundFC(n, b int64) int64 { return (n + b - 1) / b * b }

// For nonresident tree metadata, also compare the latest logged leaf
// with its home copy. Do not silently accept a different checkpoint.
func (x *fastScan) checkBaseLeaf(ctx context.Context, in inode) error {
	if u16(in.bytes, 46) == 0 {
		return nil
	}
	if u16(in.bytes, 46) != 1 || u16(in.bytes, 42) != 1 {
		return f.ErrCorrupt
	}
	n := leafFC(in)
	d := x.s.d
	if n < 1 || n >= d.blocks || d.metadataBlock(n) {
		return f.ErrCorrupt
	}
	if _, e := x.witness(n); e != nil {
		return e
	}
	before, e := x.r.before.read(ctx, n*d.block, d.block)
	if e != nil {
		return e
	}
	current, e := d.read(ctx, n*d.block, d.block)
	if e != nil {
		return e
	}
	if !bytes.Equal(before, current) || u16(current, 2) == 0 || int64(u16(current, 4)) != (d.block-12)/12 || u32(current, 12) != u32(in.bytes, 52) {
		return f.ErrCorrupt
	}
	return nil
}
func leafFC(in inode) int64 { return int64(u32(in.bytes, 56)) | int64(u16(in.bytes, 60))<<32 }

func (x *fastScan) checkNextLeaf(ctx context.Context, base, in inode, runs []f.Run) error {
	if u16(in.bytes, 46) == 0 {
		return nil
	}
	n := leafFC(in)
	if u16(base.bytes, 46) == 1 {
		if leafFC(base) != n {
			return f.ErrCorrupt
		}
		return nil
	}
	// A split may exist only as sealed edits. Its brand new index page
	// need not have reached disk. Never read that uncommitted page.
	if u16(base.bytes, 42) != 4 {
		return f.ErrCorrupt
	}
	d := x.s.d
	if e := x.newBlock(ctx, n); e != nil {
		return e
	}
	for _, run := range runs {
		if run.State == f.Data && run.Physical <= n*d.block && n*d.block < run.Physical+run.Length {
			return f.ErrCorrupt
		}
	}
	for _, c := range x.claims {
		if c.start <= n && n < c.end {
			return f.ErrCorrupt
		}
	}
	return nil
}

// Both the pre-replay and ordinary committed bitmaps must agree that
// a new block was free. Existing extents can be re-reported in place.
func (x *fastScan) newBlock(ctx context.Context, n int64) error {
	if _, e := x.witness(n); e == nil {
		return fmt.Errorf("new block shadows an ordinary log target: %w", f.ErrCorrupt)
	}
	for _, d := range []*disk{x.r.before, x.s.d} {
		if n < 1 || n >= d.blocks || d.metadataBlock(n) {
			return f.ErrCorrupt
		}
		allocated, e := d.blockUsed(ctx, n)
		if e != nil {
			return e
		}
		if allocated {
			return f.ErrCorrupt
		}
	}
	return nil
}
func atFC(runs []f.Run, off, physical int64) bool {
	i := sort.Search(len(runs), func(i int) bool { return runs[i].End() > off })
	if i == len(runs) {
		return false
	}
	r := runs[i]
	return r.State == f.Data && r.Offset <= off && r.Physical+off-r.Offset == physical
}

func (x *fastScan) operations(ctx context.Context, base []f.Run, prior, size int64, tags []fast.Record) ([]f.Run, error) {
	d := x.s.d
	var edits []f.Run
	var until int64
	growth := prior
	for _, r := range tags {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		at := int64(u32(r.Value, 4))
		count := int64(u32(r.Value, 8))
		var physical int64
		switch r.Kind {
		case fast.Add:
			physical, count = fastPhysical(r)
			if physical < 1 || physical > d.blocks-count || u16(r.Value, 8) > 32768 || at*d.block >= size {
				return nil, f.ErrCorrupt
			}
		case fast.Delete:
		default:
			return nil, f.ErrCorrupt
		}
		if count <= 0 || at < until || at+count > 1<<32 {
			return nil, f.ErrCorrupt
		}
		until = at + count
		start, end := at*d.block, min(until*d.block, size)
		if start >= size {
			continue
		}
		if start > growth {
			edits = append(edits, fcHole(growth, start))
		}
		growth = max(growth, end)
		if r.Kind == fast.Delete {
			edits = append(edits, fcHole(start, end))
			continue
		}
		if until*d.block > size {
			return nil, f.ErrCorrupt
		}
		x.blocksChecked += count
		if x.blocksChecked > 1<<23 {
			return nil, f.ErrBudget
		}
		for i := int64(0); i < count; i++ {
			if i%512 == 0 {
				if e := ctx.Err(); e != nil {
					return nil, e
				}
			}
			if atFC(base, (at+i)*d.block, (physical+i)*d.block) {
				continue
			}
			if e := x.newBlock(ctx, physical+i); e != nil {
				return nil, e
			}
		}
		edits = append(edits, f.Run{Span: f.Span{Offset: start, Length: end - start}, Member: d.member.ID, Physical: physical * d.block, State: f.Data, Reason: fmt.Sprintf("fast-commit ADD_RANGE at journal byte %d", r.Offset)})
	}
	// No trailing growth without an explicit record. Intervening sparse
	// spans must still pass root and allocated-sector checks at this seal.
	if growth < size {
		return nil, f.ErrCorrupt
	}
	return edits, nil
}
func fcHole(lo, hi int64) f.Run {
	return f.Run{Span: f.Span{Offset: lo, Length: hi - lo}, State: f.Zero, Reason: "sealed hole in fast-commit mapping"}
}

func fastMerge(ctx context.Context, key f.Key, prior, edits []f.Run, before, after int64) ([]f.Run, error) {
	w := ver.Window{Timeline: "ext4/fast", Start: 1, End: 2}
	a := ver.Stamp{Timeline: w.Timeline, Order: 1}
	b := ver.Stamp{Timeline: w.Timeline, Order: 2}
	im, e := ver.ResolveRanges(ctx, w, b, key, []ver.Update{
		{At: a, Owner: key, Size: before, Source: "earlier sealed state", Writes: prior, Reset: true},
		{At: b, Owner: key, Size: after, Source: "sealed range edits", Writes: edits},
	})
	if e != nil {
		return nil, e
	}
	if len(im.Fragments) > 32768 {
		return nil, f.ErrBudget
	}
	return im.Runs(), nil
}

// Reject missing bytes and duplicate physical blocks. For a resident
// root compare each data interval with its exact logical and physical
// address, independent of how adjacent records were split or joined.
func fastShape(in inode, runs []f.Run, b int64) error {
	root := in.bytes[40:100]
	depth, n := u16(root, 6), int(u16(root, 2))
	if depth == 1 && leafFC(in) > math.MaxInt64/b {
		return f.ErrCorrupt
	}
	if u16(root, 0) != 0xf30a || u16(root, 4) != 4 || n > 4 || depth > 1 || depth == 1 && n != 1 || in.flags&0x40000 != 0 || u32(in.bytes, 104) != 0 || u16(in.bytes, 118) != 0 {
		return f.ErrCorrupt
	}
	var at, data int64
	var physical []f.Span
	for _, r := range runs {
		if !r.Span.Valid() || r.Offset != at || r.Length%b != 0 {
			return f.ErrCorrupt
		}
		at = r.End()
		switch r.State {
		case f.Data:
			if r.Physical < b || r.Physical%b != 0 || !(f.Span{Offset: r.Physical, Length: r.Length}).Valid() {
				return f.ErrCorrupt
			}
			if depth == 1 && data == 0 && r.Offset != int64(u32(root, 12))*b {
				return f.ErrCorrupt
			}
			data += r.Length
			physical = append(physical, f.Span{Offset: r.Physical, Length: r.Length})
		case f.Zero:
			if r.Reason == "unwritten extent" {
				return f.ErrCorrupt
			}
		default:
			return f.ErrGap
		}
	}
	sectors := int64(u32(in.bytes, 28)) | int64(u16(in.bytes, 116))<<32
	if at != roundFC(in.size, b) || sectors != (data+int64(depth)*b)/512 {
		return f.ErrCorrupt
	}
	slices.SortFunc(physical, func(a, b f.Span) int { return cmp.Compare(a.Offset, b.Offset) })
	for i, r := range physical {
		if i > 0 && physical[i-1].End() > r.Offset {
			return f.ErrCorrupt
		}
		if depth == 1 && r.Offset <= leafFC(in)*b && leafFC(in)*b < r.End() {
			return f.ErrCorrupt
		}
	}
	if depth == 1 {
		if data == 0 || leafFC(in) == 0 {
			return f.ErrCorrupt
		}
		return nil
	}
	var last, total int64
	for j := 0; j < n; j++ {
		q := root[12+j*12:]
		start, count := int64(u32(q, 0))*b, int64(u16(q, 4))
		disk := (int64(u32(q, 8)) | int64(u16(q, 6))<<32) * b
		if start < last || count == 0 || count > 32768 || start+count*b > at {
			return f.ErrCorrupt
		}
		last = start + count*b
		total += count * b
		for pos := start; pos < last; {
			i := sort.Search(len(runs), func(i int) bool { return runs[i].End() > pos })
			if i == len(runs) || runs[i].State != f.Data || runs[i].Physical+pos-runs[i].Offset != disk+pos-start {
				return f.ErrCorrupt
			}
			pos = runs[i].End()
		}
	}
	if total != data {
		return f.ErrCorrupt
	}
	return nil
}
