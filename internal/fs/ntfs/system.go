package ntfs

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (d *disk) mirrorRecord(ctx context.Context, index int64) (record, error) {
	if d.recordSize <= 0 || index < 0 || index >= max(int64(4), d.cluster/d.recordSize) || d.mirror > d.limit-(index+1)*d.recordSize {
		return record{}, f.ErrRange
	}
	b, ok, e := f.Exact(ctx, d.m.View, d.mirror+index*d.recordSize, d.recordSize)
	if e != nil {
		return record{}, e
	}
	if !ok {
		return record{}, f.ErrGap
	}
	return parse(b, uint64(index), d.geometry)
}

// Compare logical bytes through the end marker. The update sequence
// marker protects one physical copy; its restored tails must still agree.
func sameRecord(a, b record) bool {
	if a.used != b.used || a.usa != b.usa || a.stride != b.stride || a.used > len(a.bytes) || b.used > len(b.bytes) || a.usa < 0 || a.usa+2 > a.used {
		return false
	}
	return bytes.Equal(a.bytes[:a.usa], b.bytes[:b.usa]) && bytes.Equal(a.bytes[a.usa+2:a.used], b.bytes[b.usa+2:b.used])
}

func systemName(r record, want string, parent ref) bool {
	hits := 0
	for _, a := range r.attrs {
		if a.kind != filename {
			continue
		}
		b := a.bytes
		if a.nonresident || len(b) < 66 || b[65] > 3 || len(b) != 66+int(b[64])*2 || reference(u64(b, 0)) != parent {
			return false
		}
		s, ok := text(b[66:])
		if !ok || s != want {
			return false
		}
		hits++
	}
	return hits == 1
}

func uniqueSystemAttribute(r record, kind uint32) (attribute, bool) {
	var a attribute
	var ok bool
	for _, v := range r.attrs {
		if v.kind == kind && v.name == "" {
			if ok || v.flags != 0 || v.initialized != v.size {
				return attribute{}, false
			}
			ok = true
			a = v
		}
	}
	return a, ok
}

// The tail sector has no authenticated link to this disk. Require the
// described master table, its declared mirror, the root, both bitmaps,
// $Boot, $LogFile and the version record to agree before enumeration.
func (d *disk) confirmSystem(ctx context.Context) (string, error) {
	var slots [8]record
	count := 0
	for _, i := range []int64{0, 1, 2, 3, 5, 6, 7} {
		marked, e := d.records.bit(ctx, i)
		if e != nil {
			return "", e
		}
		if !marked {
			return "", f.ErrCorrupt
		}
		r, e := d.read(ctx, i)
		if e != nil && !isolated(e) {
			return "", e
		}
		if i < 4 {
			if d.bitmapSub != nil && e != nil {
				return "", e
			}
			mirror, err := d.mirrorRecord(ctx, i)
			if err != nil {
				return "", err
			}
			if e == nil {
				if !sameRecord(r, mirror) {
					return "", fmt.Errorf("%w: conflicting NTFS system record %d", f.ErrCorrupt, i)
				}
				count++
			}
			r = mirror
		} else if e != nil {
			return "", e
		}
		if i == 0 && d.chain != nil {
			if e != nil || !sameRecord(r, d.chain.root) {
				return "", f.ErrCorrupt
			}
			r = d.chain.root
		}
		if i == 6 && d.volumeMap != nil {
			if !sameRecord(r, d.volumeMap.root) {
				return "", f.ErrCorrupt
			}
			r = d.volumeMap.root
		}
		if r.usa < 48 || u32(r.bytes, 44) != uint32(i) || r.seq == 0 || !r.live() || r.directory() != (i == 5) || r.base != 0 || !r.unlisted() {
			return "", f.ErrCorrupt
		}
		slots[i] = r
	}
	for i, label := range []string{"$MFT", "$MFTMirr", "$LogFile", "$Volume", "", ".", "$Bitmap", "$Boot"} {
		if label != "" && !systemName(slots[i], label, ref{5, slots[5].seq}) {
			return "", fmt.Errorf("%w: unconfirmed NTFS system name or root for record %d", f.ErrCorrupt, i)
		}
	}
	version, ok := uniqueSystemAttribute(slots[3], 0x70)
	if !ok || version.nonresident || len(version.bytes) < 12 || version.bytes[8] != 3 || version.bytes[9] != 1 || u16(version.bytes, 10) != 0 {
		return "", fmt.Errorf("%w: require a clean NTFS 3.1 volume record", f.ErrCorrupt)
	}
	var regions []f.Span
	if d.volumeMap != nil {
		for _, run := range d.volumeMap.listRuns {
			regions = append(regions, f.Span{Offset: run.Physical, Length: run.Length})
		}
	}
	if d.chain != nil {
		for _, run := range d.chain.listRuns {
			regions = append(regions, f.Span{Offset: run.Physical, Length: run.Length})
		}
	}
	for _, p := range []struct {
		index       int
		kind        uint32
		start, need int64
	}{
		{0, dataAttr, d.mft, 4 * d.recordSize},
		{0, bitmapAttr, -1, (d.count + 7) / 8},
		{1, dataAttr, d.mirror, 4 * d.recordSize},
		{2, dataAttr, -1, d.cluster},
		{6, dataAttr, -1, (d.limit/d.cluster + 7) / 8},
		{7, dataAttr, 0, d.sector},
	} {
		a, ok := uniqueSystemAttribute(slots[p.index], p.kind)
		if !ok || !a.nonresident || a.size < p.need || u64(a.bytes, 16) != 0 {
			return "", f.ErrCorrupt
		}
		if p.index == 1 && (d.volumeMap != nil || d.bitmapSub != nil) {
			p.need = max(4*d.recordSize, d.cluster)
			if a.size != p.need {
				return "", f.ErrCorrupt
			}
		}
		runs := a.joined
		if runs == nil {
			var e error
			runs, e = d.segment(a, d.m.ID, false)
			if e != nil {
				return "", e
			}
		}
		if len(runs) == 0 || runs[0].Offset != 0 || runs[len(runs)-1].End() < a.size || uint64(runs[len(runs)-1].End()) != u64(a.bytes, 40) {
			return "", f.ErrCorrupt
		}
		if p.start >= 0 && (runs[0].Physical != p.start || runs[0].Length < p.need) {
			return "", fmt.Errorf("%w: misplaced NTFS system stream %d", f.ErrCorrupt, p.index)
		}
		for _, run := range runs {
			if len(regions) >= 1<<16 {
				return "", f.ErrBudget
			}
			regions = append(regions, f.Span{Offset: run.Physical, Length: run.Length})
		}
	}
	sort.Slice(regions, func(i, j int) bool { return regions[i].Offset < regions[j].Offset })
	budget := int64(1 << 22)
	var last int64
	for _, w := range regions {
		if !w.Valid() || w.Offset < last || w.End() > d.limit {
			return "", f.ErrCorrupt
		}
		last = w.End()
		if budget < w.Length/d.cluster {
			return "", f.ErrBudget
		}
		budget -= w.Length / d.cluster
		for i := w.Offset / d.cluster; i < w.End()/d.cluster; i++ {
			if e := ctx.Err(); e != nil {
				return "", e
			}
			used, e := d.allocated.bit(ctx, i)
			if e != nil {
				return "", e
			}
			if !used {
				return "", fmt.Errorf("%w: NTFS system cluster marked free", f.ErrCorrupt)
			}
		}
	}
	return fmt.Sprintf("NTFS 3.1 root and system streams agree, four mirror records checked, %d current pairs, serial has no independent checksum", count), nil
}
