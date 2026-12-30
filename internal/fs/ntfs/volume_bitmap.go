package ntfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The volume bitmap in record 6 describes clusters. It is independent
// of the record bitmap in $MFT. The table and record allocation must
// already be mapped before following any of these references.
type volumeBitmap struct {
	root                     record
	listRuns                 []f.Run
	segments, links, mirrors int
}

func (b *volumeBitmap) evidence() string {
	form := "resident"
	if len(b.listRuns) != 0 {
		form = "nonresident"
	}
	return fmt.Sprintf("volume bitmap segments %d, linked records %d, %s list, additional mirror pairs %d, allocation and system placements checked", b.segments, b.links, form, b.mirrors)
}

// Match the entire base and require a strictly increasing series of
// unnamed DATA extents. No extra base field or unreferenced extent can
// acquire a role by having the right type alone.
func volumeEntries(r record, entries []listEntry, count int64) ([]listEntry, error) {
	if count <= 16 || count > 1<<24 || r.number != 6 || r.flags != 1 || r.seq == 0 || r.base != 0 ||
		len(r.attrs) < 3 || len(r.attrs) > 4 || len(entries) < 3 || len(entries) > 3+maxTableExtensions {
		return nil, f.ErrCorrupt
	}
	fields := map[uint32]attribute{}
	ids := map[uint16]bool{}
	for _, a := range r.attrs {
		if a.name != "" || a.flags != 0 || fields[a.kind].kind != 0 || ids[a.instance] || a.initialized != a.size {
			return nil, f.ErrCorrupt
		}
		switch a.kind {
		case 0x10, filename:
			if a.nonresident {
				return nil, f.ErrCorrupt
			}
		case attrList:
		case dataAttr:
			if !a.nonresident {
				return nil, f.ErrCorrupt
			}
		default:
			return nil, f.ErrCorrupt
		}
		fields[a.kind] = a
		ids[a.instance] = true
	}
	if fields[0x10].kind == 0 || fields[filename].kind == 0 || fields[attrList].kind == 0 {
		return nil, f.ErrCorrupt
	}
	delete(fields, attrList)
	var out []listEntry
	seen := map[uint64]bool{}
	var prior uint32
	for _, x := range entries {
		n := x.segment.index
		if x.name != "" || x.segment.seq == 0 || x.kind < prior {
			return nil, f.ErrCorrupt
		}
		prior = x.kind
		if n == 6 {
			a, ok := fields[x.kind]
			if !ok || x.segment.seq != r.seq || x.instance != a.instance || x.start != 0 {
				return nil, f.ErrCorrupt
			}
			delete(fields, x.kind)
		} else {
			if n < 16 || n >= uint64(count) || seen[n] || x.kind != dataAttr || len(seen) >= maxTableExtensions {
				return nil, f.ErrCorrupt
			}
			seen[n] = true
		}
		if x.kind == dataAttr {
			if len(out) == 0 && x.start != 0 || len(out) > 0 && x.start <= out[len(out)-1].start {
				return nil, f.ErrCorrupt
			}
			out = append(out, x)
		}
	}
	if len(fields) != 0 || len(seen) == 0 || len(out) == 0 {
		return nil, f.ErrCorrupt
	}
	return out, nil
}

func (d *disk) confirmVolumeSlot(ctx context.Context, r record, b *volumeBitmap) error {
	if d.recordSize <= 0 || d.cluster <= 0 || r.usa < 48 || len(r.bytes) < 48 || uint64(u32(r.bytes, 44)) != r.number || r.flags != 1 || r.seq == 0 || r.number >= uint64(d.count) {
		return f.ErrCorrupt
	}
	used, e := d.records.bit(ctx, int64(r.number))
	if e != nil {
		return e
	}
	if !used {
		return f.ErrCorrupt
	}
	// With a large cluster, the mirror can cover record 6 and even
	// extension records. Compare the entire restored logical record.
	if r.number < uint64(d.cluster/d.recordSize) && !(r.number == 6 && d.bitmapSub != nil) {
		other, e := d.mirrorRecord(ctx, int64(r.number))
		if e != nil {
			return e
		}
		if !sameRecord(r, other) {
			return fmt.Errorf("%w: inconsistent volume bitmap copies in record %d", f.ErrCorrupt, r.number)
		}
		b.mirrors++
	}
	return nil
}

// Build a provisional view. confirmSystem must still establish the
// mirror's actual extent and check the allocation of the bitmap, list
// and other system files, including physical overlap and cluster slack.
func (d *disk) linkedVolume(ctx context.Context, r record) (*volumeBitmap, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if d.recordSize <= 0 || d.cluster <= 0 || d.limit < d.cluster || r.number != 6 {
		return nil, f.ErrCorrupt
	}
	b := &volumeBitmap{root: r}
	if e := d.confirmVolumeSlot(ctx, r, b); e != nil {
		return nil, e
	}
	a, found := r.find(attrList)
	if !found || a.size <= 0 || a.size > 32*(3+maxTableExtensions) || a.size%32 != 0 {
		return nil, f.ErrCorrupt
	}
	entries, listRuns, e := d.tableList(ctx, r)
	if e != nil {
		return nil, e
	}
	if int64(len(entries)*32) != a.size {
		return nil, f.ErrCorrupt
	}
	links, e := volumeEntries(r, entries, d.count)
	if e != nil {
		return nil, e
	}
	b.listRuns = listRuns
	b.segments = len(links)
	b.root.attrs = nil
	for _, a := range r.attrs {
		if a.kind != attrList && a.kind != dataAttr {
			b.root.attrs = append(b.root.attrs, a)
		}
	}
	var first attribute
	var runs []f.Run
	var capacity uint64
	for i, x := range links {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		var a attribute
		if x.segment.index == r.number {
			a, _ = r.find(dataAttr)
		} else {
			child, e := d.read(ctx, int64(x.segment.index))
			if e != nil {
				return nil, e
			}
			if len(child.attrs) != 1 || child.seq != x.segment.seq || reference(child.base) != referenceFromRecord(&r) {
				return nil, f.ErrCorrupt
			}
			if e := d.confirmVolumeSlot(ctx, child, b); e != nil {
				return nil, e
			}
			b.links++
			a = child.attrs[0]
		}
		if !tableMatch(a, x) {
			return nil, f.ErrCorrupt
		}
		if i == 0 {
			first = a
			capacity = u64(a.bytes, 40)
			if a.size < (d.limit/d.cluster+7)/8 || a.initialized != a.size || capacity < uint64(a.size) ||
				capacity > uint64(d.limit) || capacity%uint64(d.cluster) != 0 {
				return nil, f.ErrCorrupt
			}
		} else if end := runs[len(runs)-1].End(); end >= first.size || x.start != uint64(end/d.cluster) {
			return nil, f.ErrCorrupt
		}
		next, e := d.segment(a, d.m.ID, false)
		if e != nil {
			return nil, e
		}
		if len(next) == 0 || len(next)+len(runs) > maxTableRuns || uint64(next[len(next)-1].End()) > capacity {
			return nil, f.ErrCorrupt
		}
		runs = append(runs, next...)
	}
	if len(runs) == 0 || uint64(runs[len(runs)-1].End()) != capacity {
		return nil, f.ErrCorrupt
	}
	first.joined = runs
	b.root.attrs = append(b.root.attrs, first)
	return b, nil
}
