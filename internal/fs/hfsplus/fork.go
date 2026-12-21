package hfsplus

import (
	"context"
	"fmt"
	"math"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type forkID struct {
	file     uint32
	resource bool
}

func (id forkID) stream() string {
	if id.resource {
		return "resource"
	}
	return ""
}

type extentRecord struct {
	id    forkID
	start uint32
	raw   []byte
}
type fork struct {
	id   forkID
	size int64
	key  f.Key
	runs []f.Run // before cropping to logical size
}
type claim struct {
	start, end int64
	id         forkID
}

func (d *disk) key(id forkID, created uint32) f.Key {
	return f.Key{Volume: d.id, Object: number(id.file), Generation: number(created) + "-" + number(u32(d.header, 68)), Stream: id.stream()}
}

// An extent is never an implicit sparse run. A zero pair terminates
// the inline array, and all remaining descriptors must also be zero.
func (d *disk) record(x extentRecord) (f.PartRef, []f.Run, error) {
	var empty f.PartRef
	if len(x.raw) != 64 {
		return empty, nil, f.ErrCorrupt
	}
	off := int64(x.start)
	var out []f.Run
	stop := false
	for i := 0; i < 64; i += 8 {
		first, n := int64(u32(x.raw, i)), int64(u32(x.raw, i+4))
		if n == 0 && first == 0 {
			stop = true
			continue
		}
		if stop || n == 0 || first == 0 || n > d.total-first || n > d.total-off {
			return empty, nil, f.ErrCorrupt
		}
		out = append(out, f.Run{Span: f.Span{Offset: off * d.block, Length: n * d.block}, State: f.Data, Member: d.m.ID, Physical: first * d.block})
		off += n
	}
	if len(out) == 0 {
		return empty, nil, nil
	}
	span := f.Span{Offset: int64(x.start) * d.block, Length: (off - int64(x.start)) * d.block}
	return f.PartRef{Source: fmt.Sprintf("%d/%t/%d", x.id.file, x.id.resource, x.start), Span: span}, out, nil
}

func (d *disk) assemble(ctx context.Context, id forkID, created uint32, raw []byte) (fork, error) {
	var empty fork
	if len(raw) != 80 || u64(raw, 0) > math.MaxInt64 {
		return empty, f.ErrCorrupt
	}
	ret := fork{id: id, size: int64(u64(raw, 0)), key: d.key(id, created)}
	blocks := int64(u32(raw, 12))
	if blocks > d.total || ret.size > blocks*d.block {
		return empty, f.ErrCorrupt
	}
	extra := d.extra[id]
	if len(extra) > 4095 {
		return empty, f.ErrBudget
	}
	recs := make([]extentRecord, 1, 1+len(extra))
	recs[0] = extentRecord{id: id, raw: raw[16:]}
	recs = append(recs, extra...)
	refs := make([]f.PartRef, 0, len(recs))
	parts := make(map[string]f.Part, len(recs))
	for i, x := range recs {
		if e := ctx.Err(); e != nil {
			return empty, e
		}
		ref, runs, e := d.record(x)
		if e != nil {
			return empty, e
		}
		if len(runs) == 0 {
			if blocks == 0 && len(recs) == 1 {
				return ret, nil
			}
			return empty, f.ErrCorrupt
		}
		if i+1 < len(recs) && len(runs) != 8 {
			return empty, f.ErrCorrupt
		}
		if i > 0 && (x.start == 0 || recs[i-1].start >= x.start) || ref.Span.End() > blocks*d.block {
			return empty, f.ErrCorrupt
		}
		refs = append(refs, ref)
		parts[ref.Source] = f.Part{Owner: d.key(x.id, created), Ref: ref, Runs: runs}
	}
	joined, e := f.JoinParts(ctx, ret.key, f.Span{Length: blocks * d.block}, refs, func(_ context.Context, ref f.PartRef) (f.Part, error) {
		p, ok := parts[ref.Source]
		if !ok {
			return f.Part{}, f.ErrGap
		}
		return p, nil
	})
	if e != nil {
		return empty, e
	}
	ret.runs = joined
	return ret, nil
}
func trim(runs []f.Run, n int64) []f.Run {
	var out []f.Run
	for _, r := range runs {
		if r.Offset >= n {
			break
		}
		r.Length = min(r.Length, n-r.Offset)
		out = append(out, r)
	}
	return out
}

func (d *disk) reserve(x fork) error {
	for _, part := range x.runs {
		if part.State != f.Data {
			continue
		}
		if len(d.claims) >= 1<<19 {
			return f.ErrBudget
		}
		d.claims = append(d.claims, claim{part.Physical, part.Physical + part.Length, x.id})
	}
	return nil
}

// HFS+ forks cannot share blocks with each other or system files.
// Submit the entire allocation before cropping at the logical EOF.
func (d *disk) conflicts(ctx context.Context) (map[forkID]bool, error) {
	claims := make([]u.Claim, len(d.claims))
	for i, p := range d.claims {
		claims[i] = u.Claim{Member: "data", Span: f.Span{Offset: p.start, Length: p.end - p.start}}
	}
	hits, e := u.FindOverlaps(ctx, []f.Slot{{ID: "data", Size: d.total * d.block}}, claims)
	if e != nil {
		return nil, e
	}
	bad := map[forkID]bool{}
	for _, h := range hits {
		bad[d.claims[h.Index].id] = true
	}
	return bad, nil
}
func (d *disk) special(ctx context.Context, id uint32, at int) (f.View, error) {
	x, e := d.assemble(ctx, forkID{file: id}, 0, d.header[at:at+80])
	if e != nil {
		return nil, e
	}
	for _, r := range x.runs {
		if r.State != f.Data {
			return nil, f.ErrGap
		}
	}
	if e = d.reserve(x); e != nil {
		return nil, e
	}
	if x.size == 0 {
		return nil, nil
	}
	return d.vol.Map("system-"+number(id), x.size, trim(x.runs, x.size))
}

func (d *disk) verifiedSystem(ctx context.Context) error {
	bad, e := d.conflicts(ctx)
	if e != nil {
		return e
	}
	if len(bad) > 0 {
		return f.ErrCorrupt
	}
	for _, p := range d.claims {
		if p.id.file == 5 {
			continue
		}
		for off := p.start; off < p.end; off += d.block {
			if e := ctx.Err(); e != nil {
				return e
			}
			used, e := d.allocation.At(ctx, uint64(off/d.block))
			if e != nil {
				return e
			}
			if used != 1 {
				return f.ErrCorrupt
			}
		}
	}
	return nil
}

func (d *disk) system(ctx context.Context) error {
	// Reserved sectors can span more than one small allocation block.
	first := (1536 + d.block - 1) / d.block * d.block
	last := d.total*d.block - (1024+d.block-1)/d.block*d.block
	d.claims = []claim{{0, first, forkID{}}, {last, d.total * d.block, forkID{}}}
	bitmap, e := d.special(ctx, 6, 112)
	if e != nil {
		return e
	}
	if bitmap == nil || bitmap.Descriptor().Read.Length < (d.total+7)/8 {
		return f.ErrCorrupt
	}
	d.allocation, e = cluster.NewTable(bitmap, bitmap.Descriptor().Read, 1, cluster.MSB0)
	if e != nil {
		return e
	}
	ext, e := d.special(ctx, 3, 192)
	if e != nil {
		return e
	}
	if ext == nil {
		return f.ErrCorrupt
	}
	if e = d.verifiedSystem(ctx); e != nil {
		return e
	}
	e = d.walk(ctx, ext, false, func(key string, row []byte) error {
		raw := []byte(key)
		id := forkID{file: u32(raw, 2), resource: raw[0] == 255}
		if len(row) != 64 || id.file == 3 || id.file == 6 {
			return f.ErrCorrupt
		}
		x := extentRecord{id: id, start: u32(raw, 6), raw: row}
		if id.file == 5 {
			_, runs, e := d.record(x)
			if e != nil {
				return e
			}
			return d.reserve(fork{id: id, runs: runs})
		}
		d.extra[id] = append(d.extra[id], x)
		return nil
	})
	if e != nil {
		return e
	}
	d.cat, e = d.special(ctx, 4, 272)
	if e != nil {
		return e
	}
	if d.cat == nil {
		return f.ErrCorrupt
	}
	attrs, e := d.special(ctx, 8, 352)
	if e != nil {
		return e
	}
	if _, e = d.special(ctx, 7, 432); e != nil {
		return e
	}
	if e = d.verifiedSystem(ctx); e != nil {
		return e
	}
	if attrs != nil {
		// Nonempty attributes may contain decmpfs or further allocation
		// records. Do not mistake encoded data for an ordinary file fork.
		h, ok, e := f.Exact(ctx, attrs, 0, 40)
		if e != nil {
			return e
		}
		if !ok {
			return f.ErrGap
		}
		if h[8] != 1 || u16(h, 14) != 0 || u32(h, 16) != 0 || u32(h, 20) != 0 {
			return f.ErrCorrupt
		}
	}
	return nil
}
