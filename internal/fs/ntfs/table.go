package ntfs

import (
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	maxTableExtensions = 64
	maxTableRuns       = 1 << 14
)

// The base record must be readable without consulting any list. A linked
// record must in turn fit in a prefix established BEFORE following its
// reference. Never infer that a table continues at the next disk cluster.
type tableChain struct {
	root     record
	slots    []int64
	listRuns []f.Run
	detail   string
}

func (d *disk) tableExtension(ctx context.Context, base record, entry listEntry, runs []f.Run, count int64) ([]f.Run, error) {
	n := entry.segment.index
	if n < 16 || n >= uint64(count) || entry.segment.seq == 0 || entry.kind != dataAttr || entry.name != "" || len(runs) == 0 {
		return nil, f.ErrCorrupt
	}
	end := runs[len(runs)-1].End()
	if entry.start != uint64(end/d.cluster) || (int64(n)+1)*d.recordSize > end {
		return nil, f.ErrCorrupt
	}
	view, e := d.v.Map("mft-prefix", end, runs)
	if e != nil {
		return nil, e
	}
	b, ok, e := f.Exact(ctx, view, int64(n)*d.recordSize, d.recordSize)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	rec, e := parse(b, n, d.geometry)
	if e != nil {
		return nil, e
	}
	if rec.usa < 48 || uint64(u32(rec.bytes, 44)) != n || rec.flags != 1 || rec.seq != entry.segment.seq ||
		reference(rec.base) != referenceFromRecord(&base) || len(rec.attrs) != 1 {
		return nil, f.ErrCorrupt
	}
	a := rec.attrs[0]
	if a.kind != dataAttr || !a.nonresident || a.name != "" || a.flags != 0 || a.instance != entry.instance ||
		len(a.bytes) < 64 || u64(a.bytes, 16) != entry.start || u16(a.bytes, 34) != 0 {
		return nil, f.ErrCorrupt
	}
	return d.segment(a, d.m.ID, false)
}

// The record and cluster bitmaps cannot yet be consulted. Permit a
// single fully initialized attribute on the corroborated root, then
// check ALL of its clusters together with the other system streams
// before allowing any user lookup. Never ask fileRuns to infer a
// user's cluster status from uninitialized bitmaps.
func (d *disk) tableList(ctx context.Context, root record) ([]listEntry, []f.Run, error) {
	a, ok := root.find(attrList)
	if !ok || a.name != "" || a.flags != 0 || a.size <= 0 || a.initialized != a.size {
		return nil, nil, f.ErrCorrupt
	}
	if !a.nonresident {
		entries, err := parseList(ctx, a.bytes)
		return entries, nil, err
	}
	// Only unnamed entries are supported. Bound the read independently
	// of both the allocation length and the general list parser.
	if a.size > 32*(4+maxTableExtensions) || a.size%32 != 0 || len(a.bytes) < 64 ||
		u64(a.bytes, 16) != 0 || u16(a.bytes, 34) != 0 || d.cluster <= 0 {
		return nil, nil, f.ErrCorrupt
	}
	parts, err := d.segment(a, d.m.ID, false)
	if err != nil {
		return nil, nil, err
	}
	if len(parts) == 0 || parts[0].Offset != 0 || parts[len(parts)-1].End() != ((a.size-1)/d.cluster+1)*d.cluster ||
		uint64(parts[len(parts)-1].End()) != u64(a.bytes, 40) {
		return nil, nil, f.ErrCorrupt
	}
	a.joined = parts
	viewRuns, err := d.decodeRuns(a, d.m.ID)
	if err != nil {
		return nil, nil, err
	}
	view, err := d.v.Map("mft-attribute-list", a.size, viewRuns)
	if err != nil {
		return nil, nil, err
	}
	raw, complete, err := f.Exact(ctx, view, 0, a.size)
	if err != nil {
		return nil, nil, err
	}
	if !complete {
		return nil, nil, f.ErrGap
	}
	entries, err := parseList(ctx, raw)
	if err != nil {
		return nil, nil, err
	}
	if int64(len(entries)*32) != a.size {
		return nil, nil, f.ErrCorrupt
	}
	return entries, parts, nil
}

func (c *tableChain) listKind() string {
	if len(c.listRuns) > 0 {
		return "nonresident"
	}
	return "resident"
}

// Accept one complete list attribute. The bitmap and both identifying attributes
// have to live in the base. Other layouts require their own independent
// bootstrap proofs. The returned form is used for metadata only.
func (d *disk) linkedMFT(ctx context.Context, r record) (*tableChain, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if r.number != 0 || r.flags != 1 || r.seq == 0 || r.usa < 48 || r.base != 0 || len(r.attrs) != 5 {
		return nil, f.ErrCorrupt
	}
	mirror, e := d.mirrorRecord(ctx, 0)
	if e != nil {
		return nil, e
	}
	if !sameRecord(r, mirror) {
		return nil, fmt.Errorf("%w: conflicting linked MFT roots", f.ErrCorrupt)
	}
	byID := make(map[uint16]attribute)
	kinds := make(map[uint32]bool)
	joint := r
	joint.attrs = nil
	var leader int
	for _, a := range r.attrs {
		if _, dupe := byID[a.instance]; dupe || a.name != "" || a.flags != 0 || kinds[a.kind] || a.initialized != a.size {
			return nil, f.ErrCorrupt
		}
		byID[a.instance] = a
		kinds[a.kind] = true
		switch a.kind {
		case attrList:
			continue
		case 0x10, filename:
			if a.nonresident {
				return nil, f.ErrCorrupt
			}
		case bitmapAttr:
			if !a.nonresident {
				return nil, f.ErrCorrupt
			}
		case dataAttr:
			if !a.nonresident || len(a.bytes) < 64 || u64(a.bytes, 16) != 0 || u16(a.bytes, 34) != 0 {
				return nil, f.ErrCorrupt
			}
			leader = len(joint.attrs)
		default:
			return nil, f.ErrCorrupt
		}
		joint.attrs = append(joint.attrs, a)
	}
	entries, listRuns, e := d.tableList(ctx, r)
	if e != nil {
		return nil, e
	}
	// Four base attributes, plus one entry per extension.
	if len(entries) < 5 || len(entries) > 4+maxTableExtensions {
		return nil, f.ErrCorrupt
	}
	var rest []listEntry
	for _, entry := range entries {
		if entry.segment.index != 0 {
			if entry.kind != dataAttr || entry.name != "" || entry.start == 0 {
				return nil, f.ErrCorrupt
			}
			rest = append(rest, entry)
			continue
		}
		a, ok := byID[entry.instance]
		if !ok || entry.kind != a.kind || entry.name != "" || entry.start != 0 || entry.segment.seq != r.seq ||
			a.kind == dataAttr && len(rest) > 0 {
			return nil, f.ErrCorrupt
		}
		delete(byID, entry.instance)
	}
	if len(byID) != 1 || len(rest) == 0 {
		return nil, f.ErrCorrupt
	}
	a := &joint.attrs[leader]
	count := a.size / d.recordSize
	if count <= 16 || count > 1<<24 || a.size%d.recordSize != 0 {
		return nil, f.ErrCorrupt
	}
	allocated := u64(a.bytes, 40)
	if allocated < uint64(a.size) || allocated > uint64(d.limit) || allocated%uint64(d.cluster) != 0 {
		return nil, f.ErrCorrupt
	}
	parts, e := d.segment(*a, d.m.ID, false)
	if e != nil {
		return nil, e
	}
	if len(parts) == 0 || parts[0].Physical != d.mft || parts[0].Length < 4*d.recordSize {
		return nil, f.ErrCorrupt
	}
	seen := make(map[uint64]bool)
	var slots []int64
	for _, entry := range rest {
		if seen[entry.segment.index] || parts[len(parts)-1].End() >= a.size {
			return nil, f.ErrCorrupt
		}
		more, e := d.tableExtension(ctx, r, entry, parts, count)
		if e != nil {
			return nil, e
		}
		if len(more) == 0 || len(more)+len(parts) > maxTableRuns || uint64(more[len(more)-1].End()) > allocated {
			return nil, f.ErrCorrupt
		}
		parts = append(parts, more...)
		seen[entry.segment.index] = true
		slots = append(slots, int64(entry.segment.index))
	}
	if uint64(parts[len(parts)-1].End()) != allocated {
		return nil, f.ErrCorrupt
	}
	physical := append([]f.Run(nil), parts...)
	sort.Slice(physical, func(i, j int) bool { return physical[i].Physical < physical[j].Physical })
	var last int64
	for _, run := range physical {
		if run.State != f.Data || run.Physical < last {
			return nil, f.ErrCorrupt
		}
		last = run.Physical + run.Length
	}
	a.joined = parts
	return &tableChain{root: joint, slots: slots, listRuns: listRuns}, nil
}

// The table is still provisional until the MFT bitmap, mirror pairs,
// system stream placements and volume allocation bits corroborate it.
func (d *disk) confirmTable(ctx context.Context) error {
	for _, n := range d.chain.slots {
		used, e := d.records.bit(ctx, n)
		if e != nil {
			return e
		}
		if !used {
			return fmt.Errorf("%w: unused MFT extension", f.ErrCorrupt)
		}
	}
	proof, e := d.confirmSystem(ctx)
	if e != nil {
		return e
	}
	d.chain.detail = proof
	return nil
}
