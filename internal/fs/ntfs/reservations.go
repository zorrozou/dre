package ntfs

import (
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type reservedRanges []f.Span

// Used does not mean owned by this file. Reserve known system and
// directory streams including their allocated slack, on disk only.
// Resident attributes are handled separately by the fixup-aware reader.
func (d *disk) reserve(w f.Span, list bool) error {
	if !w.Valid() || w.End() > d.limit {
		return f.ErrRange
	}
	if len(d.system)+len(d.lists) >= 1<<18 {
		return f.ErrBudget
	}
	if list {
		d.lists = append(d.lists, w)
	} else {
		d.system = append(d.system, w)
	}
	return nil
}
func (d *disk) reserveRecord(ctx context.Context, r record) error {
	if !r.live() {
		return nil
	}
	system := r.number < 16 || r.directory() || extended(r) || (r.base != 0 && reference(r.base).index < 16)
	for _, a := range r.attrs {
		if e := ctx.Err(); e != nil {
			return e
		}
		if !a.nonresident || !system && a.kind == dataAttr {
			continue
		}
		parts := a.joined
		var e error
		if parts == nil {
			parts, e = d.segment(a, d.m.ID, true)
		}
		if e != nil {
			if isolated(e) {
				d.unknownMetadata++
				continue
			}
			return e
		}
		for _, p := range parts {
			if p.State != f.Data {
				continue
			}
			if e = d.reserve(f.Span{Offset: p.Physical, Length: p.Length}, a.kind == attrList); e != nil {
				return e
			}
		}
	}
	return nil
}

func extended(r record) bool {
	// $Extend children can be allocated outside the fixed system slots.
	for _, a := range r.attrs {
		if a.kind == filename && !a.nonresident && len(a.bytes) >= 66 && reference(u64(a.bytes, 0)).index == 11 {
			return true
		}
	}
	return false
}

func (d *disk) reserveSystem(ctx context.Context) error {
	// Boot pointers remain useful for excluding the two table starts even
	// if a corresponding file record is torn.
	for _, at := range []int64{d.mft, d.mirror} {
		if e := d.reserve(f.Span{Offset: at, Length: min(max(d.cluster, 4*d.recordSize), d.limit-at)}, false); e != nil {
			return e
		}
	}
	if d.volumeMap != nil {
		// Neither a user list nor file data may come from the allocation map.
		if e := d.reserveRecord(ctx, d.volumeMap.root); e != nil {
			return e
		}
		for _, r := range d.volumeMap.listRuns {
			if e := d.reserve(f.Span{Offset: r.Physical, Length: r.Length}, false); e != nil {
				return e
			}
		}
	}
	parts := d.mftRuns
	if d.chain != nil {
		// Include the tail of the confirmed allocation even when it lies
		// beyond the logical MFT view, before directory enumeration.
		a, ok := d.chain.root.find(dataAttr)
		if !ok || len(a.joined) == 0 {
			return f.ErrCorrupt
		}
		parts = a.joined
		// Include complete linked bitmap runs, also when no bitmap extent
		// is in record zero and when the last cluster has unused space.
		if d.chain.bitmapLinks > 0 {
			bitmap, ok := d.chain.root.find(bitmapAttr)
			if !ok || len(bitmap.joined) == 0 {
				return f.ErrCorrupt
			}
			for _, p := range bitmap.joined {
				if e := d.reserve(f.Span{Offset: p.Physical, Length: p.Length}, false); e != nil {
					return e
				}
			}
		}
		// A user's external attribute list may be read from the list pool,
		// but the bootstrap list is reserved for the system exclusively.
		for _, run := range d.chain.listRuns {
			if e := d.reserve(f.Span{Offset: run.Physical, Length: run.Length}, false); e != nil {
				return e
			}
		}
	}
	for _, p := range parts {
		if p.State == f.Data {
			if e := d.reserve(f.Span{Offset: p.Physical, Length: p.Length}, false); e != nil {
				return e
			}
		}
	}
	for i := int64(0); i < min(int64(16), d.count); i++ {
		r, e := d.read(ctx, i)
		if e != nil && !isolated(e) {
			return e
		}
		if i < 4 && (e != nil || i == 0 && d.mirrorUsed) {
			r, e = d.mirrorRecord(ctx, i)
			if e != nil && !isolated(e) {
				return e
			}
		}
		if e != nil && i < 12 {
			d.unknownMetadata++
		}
		if e == nil {
			d.rootFiles.observe(r)
			if e = d.reserveRecord(ctx, r); e != nil {
				return e
			}
		}
	}
	return nil
}

func (set *reservedRanges) normalize() {
	rows := *set
	sort.Slice(rows, func(i, j int) bool { return rows[i].Offset < rows[j].Offset })
	out := rows[:0]
	for _, row := range rows {
		if n := len(out); n > 0 && row.Offset <= out[n-1].End() {
			prev := &out[n-1]
			prev.Length = max(prev.Length, row.End()-prev.Offset)
		} else {
			out = append(out, row)
		}
	}
	*set = out
}

func (set reservedRanges) contains(offset int64) bool {
	i := sort.Search(len(set), func(k int) bool { return set[k].End() > offset })
	return i < len(set) && set[i].Offset <= offset
}
