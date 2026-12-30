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
	root           record
	slots          []int64
	listRuns       []f.Run
	dataSegments   int
	packed         int
	bitmapLinks    int
	bitmapSegments int
	detail         string
}

// A packed extension is still one FILE record with one sequence and
// one bitmap allocation bit. Require a separate instance for each listed
// attribute. Decode the record once, inside the verified table prefix,
// and defer the bitmap run list until the table is complete.
type tablePair struct {
	data, bitmap listEntry
	saved        attribute
}

func tableMatch(a attribute, x listEntry) bool {
	return a.kind == x.kind && x.name == "" && a.nonresident && a.name == "" && a.flags == 0 && a.instance == x.instance &&
		len(a.bytes) >= 64 && u64(a.bytes, 16) == x.start && u16(a.bytes, 34) == 0
}

func (p *tablePair) accept(entry listEntry, attrs []attribute) (attribute, error) {
	if p == nil {
		if len(attrs) != 1 || !tableMatch(attrs[0], entry) {
			return attribute{}, f.ErrCorrupt
		}
		return attrs[0], nil
	}
	if len(attrs) != 2 || p.saved.kind != 0 || entry != p.data || entry.kind != dataAttr ||
		p.bitmap.kind != bitmapAttr || p.bitmap.segment != entry.segment || p.bitmap.instance == entry.instance ||
		!tableMatch(attrs[0], entry) || !tableMatch(attrs[1], p.bitmap) {
		return attribute{}, f.ErrCorrupt
	}
	p.saved = attrs[1]
	return attrs[0], nil
}

// Locate a single extension in already mapped table records. A bitmap
// link never extends the prefix within which other links can be read.
func (d *disk) tableAttribute(ctx context.Context, base record, entry listEntry, runs []f.Run, count int64, pair *tablePair) (attribute, error) {
	n := entry.segment.index
	if count <= 16 || count > 1<<24 || d.recordSize <= 0 || d.cluster <= 0 ||
		n < 16 || n >= uint64(count) || entry.segment.seq == 0 || entry.name != "" ||
		(entry.kind != dataAttr && entry.kind != bitmapAttr) || len(runs) == 0 {
		return attribute{}, f.ErrCorrupt
	}
	end := runs[len(runs)-1].End()
	if (entry.kind == dataAttr && entry.start != uint64(end/d.cluster)) || int64(n) >= end/d.recordSize {
		return attribute{}, f.ErrCorrupt
	}
	if pair != nil && entry.kind == bitmapAttr {
		if entry != pair.bitmap || pair.saved.kind != bitmapAttr || !tableMatch(pair.saved, entry) {
			return attribute{}, f.ErrCorrupt
		}
		return pair.saved, nil
	}
	view, e := d.v.Map("mft-prefix", end, runs)
	if e != nil {
		return attribute{}, e
	}
	b, ok, e := f.Exact(ctx, view, int64(n)*d.recordSize, d.recordSize)
	if e != nil {
		return attribute{}, e
	}
	if !ok {
		return attribute{}, f.ErrGap
	}
	rec, e := parse(b, n, d.geometry)
	if e != nil {
		return attribute{}, e
	}
	if rec.usa < 48 || uint64(u32(rec.bytes, 44)) != n || rec.flags != 1 || rec.seq != entry.segment.seq ||
		reference(rec.base) != referenceFromRecord(&base) {
		return attribute{}, f.ErrCorrupt
	}
	return pair.accept(entry, rec.attrs)
}

func (d *disk) tableExtension(ctx context.Context, base record, entry listEntry, runs []f.Run, count int64, pair *tablePair) ([]f.Run, error) {
	if entry.kind != dataAttr {
		return nil, f.ErrCorrupt
	}
	a, err := d.tableAttribute(ctx, base, entry, runs, count, pair)
	if err != nil {
		return nil, err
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
	id := "mft-attribute-list"
	if root.number == 6 {
		id = "volume-attribute-list"
	}
	view, err := d.v.Map(id, a.size, viewRuns)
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

type tableLinks struct {
	data, bitmap []listEntry
	slots        []int64
	pairs        map[uint64]*tablePair
}

// Match all attributes of the base record except the list itself. A linked
// slot may pair one DATA extension with one distinct BITMAP attribute.
func matchTableLinks(seq uint16, base map[uint16]attribute, entries []listEntry) (tableLinks, error) {
	var links tableLinks
	if len(entries) < 4 || len(entries) > 4+maxTableExtensions {
		return tableLinks{}, f.ErrCorrupt
	}
	seen := make(map[uint64]listEntry)
	matched := make(map[uint16]bool)
	for _, entry := range entries {
		if entry.name != "" || entry.kind == attrList || entry.segment.seq == 0 {
			return tableLinks{}, f.ErrCorrupt
		}
		n := entry.segment.index
		if n == 0 {
			a, ok := base[entry.instance]
			if !ok || matched[entry.instance] || a.kind != entry.kind || entry.start != 0 || entry.segment.seq != seq ||
				(a.kind == dataAttr && len(links.data) > 0) || (a.kind == bitmapAttr && len(links.bitmap) > 0) {
				return tableLinks{}, f.ErrCorrupt
			}
			matched[entry.instance] = true
			continue
		}
		if n < 16 || n >= 1<<24 || len(links.data)+len(links.bitmap) >= maxTableExtensions {
			return tableLinks{}, f.ErrCorrupt
		}
		if first, found := seen[n]; found {
			if first.kind != dataAttr || entry.kind != bitmapAttr || entry.segment != first.segment || entry.instance == first.instance || links.pairs[n] != nil {
				return tableLinks{}, f.ErrCorrupt
			}
			if links.pairs == nil {
				links.pairs = make(map[uint64]*tablePair)
			}
			links.pairs[n] = &tablePair{data: first, bitmap: entry}
		} else {
			seen[n] = entry
			links.slots = append(links.slots, int64(n))
		}
		switch entry.kind {
		case dataAttr:
			if entry.start == 0 {
				return tableLinks{}, f.ErrCorrupt
			}
			links.data = append(links.data, entry)
		case bitmapAttr:
			links.bitmap = append(links.bitmap, entry)
		default:
			return tableLinks{}, f.ErrCorrupt
		}

	}
	if len(matched) != len(base)-1 || len(links.slots) == 0 {
		return tableLinks{}, f.ErrCorrupt
	}
	return links, nil
}

// Both identifying attributes and the first table extent must live in the
// base. Establish the complete table before following any bitmap links.
func (d *disk) linkedMFT(ctx context.Context, r record) (*tableChain, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if d.recordSize <= 0 || d.cluster <= 0 || r.number != 0 || r.flags != 1 || r.seq == 0 || r.usa < 48 || r.base != 0 || (len(r.attrs) != 4 && len(r.attrs) != 5) {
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
	leader := -1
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
	if leader < 0 || !kinds[0x10] || !kinds[filename] || !kinds[attrList] {
		return nil, f.ErrCorrupt
	}
	entries, listRuns, e := d.tableList(ctx, r)
	if e != nil {
		return nil, e
	}
	links, e := matchTableLinks(r.seq, byID, entries)
	if e != nil || (!kinds[bitmapAttr] && len(links.bitmap) == 0) {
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
	for _, entry := range links.data {
		if parts[len(parts)-1].End() >= a.size {
			return nil, f.ErrCorrupt
		}
		more, e := d.tableExtension(ctx, r, entry, parts, count, links.pairs[entry.segment.index])
		if e != nil {
			return nil, e
		}
		if len(more) == 0 || len(more)+len(parts) > maxTableRuns || uint64(more[len(more)-1].End()) > allocated {
			return nil, f.ErrCorrupt
		}
		parts = append(parts, more...)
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
	chain := &tableChain{root: joint, slots: links.slots, listRuns: listRuns, dataSegments: 1 + len(links.data), packed: len(links.pairs)}
	if len(links.bitmap) > 0 {
		if e = d.joinTableBitmap(ctx, chain, links, parts, count); e != nil {
			return nil, e
		}
	}
	return chain, nil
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
