package ntfs

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const maxEntries = 8192

type listEntry struct {
	kind     uint32
	name     string
	start    uint64
	segment  ref
	instance uint16
}

func (a listEntry) location() string {
	return fmt.Sprintf("%d/%d/%d", a.segment.index, a.segment.seq, a.instance)
}

// An identity is the segment reference (including sequence) plus the
// instance in that record. The name and lowest VCN must also match.
func parseList(ctx context.Context, raw []byte) ([]listEntry, error) {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return nil, f.ErrCorrupt
	}
	var entries []listEntry
	type slot struct {
		record   uint64
		instance uint16
	}
	seen := map[slot]bool{}
	for len(raw) > 0 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if len(raw) < 26 || len(entries) >= maxEntries {
			return nil, f.ErrCorrupt
		}
		size := int(u16(raw, 4))
		if size < 32 || size%8 != 0 || size > len(raw) {
			return nil, f.ErrCorrupt
		}
		b := raw[:size]
		raw = raw[size:]
		x := listEntry{kind: u32(b, 0), start: u64(b, 8), segment: reference(u64(b, 16)), instance: u16(b, 24)}
		if x.kind == 0 || x.kind == attrList || x.kind == math.MaxUint32 || x.start > math.MaxInt64 ||
			len(entries) > 0 && x.kind < entries[len(entries)-1].kind {
			return nil, f.ErrCorrupt
		}
		if n := int(b[6]) * 2; n > 0 {
			off := int(b[7])
			if off < 26 || off%2 != 0 || off+n > len(b) {
				return nil, f.ErrCorrupt
			}
			name, valid := text(b[off : off+n])
			if !valid {
				return nil, f.ErrCorrupt
			}
			x.name = name
		}
		id := slot{x.segment.index, x.instance}
		if seen[id] {
			return nil, f.ErrCorrupt
		}
		seen[id] = true
		entries = append(entries, x)
	}
	return entries, nil
}

func (d *disk) list(ctx context.Context, r record) ([]listEntry, error) {
	var attr attribute
	for _, a := range r.attrs {
		if a.kind == attrList {
			if attr.kind != 0 {
				return nil, f.ErrCorrupt
			}
			attr = a
		}
	}
	if r.base != 0 || r.seq == 0 || attr.name != "" || attr.flags != 0 || attr.size <= 0 || attr.size > 1<<20 || attr.initialized != attr.size {
		return nil, f.ErrCorrupt
	}
	if !attr.nonresident {
		return parseList(ctx, attr.bytes)
	}
	// An external list is itself a single non-sparse data stream. Never
	// follow references from a partly initialized, reused or unreadable list.
	runs, e := d.fileRuns(ctx, r, attr)
	if e != nil {
		return nil, e
	}
	status := f.Live
	if !r.live() {
		status = f.Deleted
	}
	v, e := d.v.MapObject("attribute-list", f.Object{Size: attr.size, Status: status, Runs: runs})
	if e != nil {
		return nil, e
	}
	raw, ok, e := f.Exact(ctx, v, 0, attr.size)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return parseList(ctx, raw)
}

type carrier struct {
	record     *record
	byInstance map[uint16]int
	err        error
}
type lookup struct {
	d     *disk
	base  *record
	cache map[uint64]carrier
}

func (l *lookup) read(ctx context.Context, n uint64) carrier {
	d, r := l.d, l.base
	if n != r.number {
		if n < 24 || n >= uint64(d.count) {
			return carrier{err: f.ErrCorrupt}
		}
		if len(l.cache) >= 4096 || int64(len(l.cache)+1)*d.recordSize > 16<<20 {
			return carrier{err: f.ErrBudget}
		}
		active, e := d.records.bit(ctx, int64(n))
		if e != nil {
			return carrier{err: e}
		}
		if active != r.live() {
			return carrier{err: f.ErrCorrupt}
		}
		ext, e := d.read(ctx, int64(n))
		if e != nil {
			return carrier{err: e}
		}
		if ext.live() != r.live() || reference(ext.base) != (ref{r.number, r.seq}) || !ext.unlisted() {
			return carrier{err: f.ErrCorrupt}
		}
		r = &ext
	}
	result := carrier{record: r, byInstance: map[uint16]int{}}
	for i, a := range r.attrs {
		if _, ok := result.byInstance[a.instance]; ok {
			return carrier{err: f.ErrCorrupt}
		}
		result.byInstance[a.instance] = i
	}
	return result
}

func (l *lookup) get(ctx context.Context, x listEntry) (attribute, error) {
	if e := ctx.Err(); e != nil {
		return attribute{}, e
	}
	if x.segment.seq == 0 {
		return attribute{}, f.ErrCorrupt
	}
	c, ok := l.cache[x.segment.index]
	if !ok {
		c = l.read(ctx, x.segment.index)
		l.cache[x.segment.index] = c
	}
	if c.err != nil {
		return attribute{}, c.err
	}
	i, ok := c.byInstance[x.instance]
	if !ok || x.segment.seq != c.record.seq {
		return attribute{}, f.ErrCorrupt
	}
	a := c.record.attrs[i]
	if x.kind != a.kind || x.name != a.name || a.nonresident && x.start != u64(a.bytes, 16) || !a.nonresident && x.start != 0 {
		return attribute{}, f.ErrCorrupt
	}
	a.carrier = c.record
	return a, nil
}

func (l *lookup) owner(a attribute) f.Key {
	r := a.carrier
	id := ref{r.number, r.seq}
	if r.base != 0 {
		id = reference(r.base)
	}
	return f.Key{Volume: l.d.id, Object: strconv.FormatUint(id.index, 10), Generation: strconv.Itoa(int(id.seq)), Stream: a.name}
}

// Only the first extent declares sizes. List offsets bound the expected
// intervals. Each actual record independently supplies the final VCN.
func (l *lookup) stream(ctx context.Context, entries []listEntry) (attribute, error) {
	var none attribute
	if len(entries) == 0 || entries[0].start != 0 {
		return none, f.ErrCorrupt
	}
	head, e := l.get(ctx, entries[0])
	if e != nil {
		return none, e
	}
	head.proof = fmt.Sprintf("first segment/sequence/instance %s, %d list entries", entries[0].location(), len(entries))
	if !head.nonresident || head.size == 0 {
		if len(entries) != 1 {
			return none, f.ErrCorrupt
		}
		return head, nil
	}
	d := l.d
	total := int64(u64(head.bytes, 40))
	if head.flags&^uint16(0x8001) != 0 || total < head.size || total%d.cluster != 0 {
		return none, f.ErrCorrupt
	}
	refs := make([]f.PartRef, 0, len(entries))
	bySource := make(map[string]listEntry, len(entries))
	for i, x := range entries {
		if x.start >= uint64(total/d.cluster) {
			return none, f.ErrCorrupt
		}
		end := uint64(total / d.cluster)
		if i+1 < len(entries) {
			end = entries[i+1].start
		}
		if end <= x.start || end > uint64(total/d.cluster) {
			return none, f.ErrCorrupt
		}
		id := x.location()
		bySource[id] = x
		if i > 0 && i <= 16 {
			head.proof += fmt.Sprintf(", VCN %d at %s", x.start, id)
		} else if i == 17 {
			head.proof += ", further references omitted"
		}
		refs = append(refs, f.PartRef{Source: id, Span: f.Span{Offset: int64(x.start) * d.cluster, Length: int64(end-x.start) * d.cluster}})
	}
	load := func(ctx context.Context, ref f.PartRef) (f.Part, error) {
		a, e := l.get(ctx, bySource[ref.Source])
		if e != nil {
			return f.Part{}, e
		}
		if !a.nonresident || a.flags&^uint16(0x8000) != head.flags&^uint16(0x8000) {
			return f.Part{}, f.ErrCorrupt
		}
		if head.flags&1 != 0 && u16(a.bytes, 34) != u16(head.bytes, 34) {
			return f.Part{}, f.ErrCorrupt
		}
		runs, e := d.segment(a, d.m.ID, head.flags&0x8001 != 0)
		if e != nil {
			return f.Part{}, e
		}
		span := f.Span{Offset: runs[0].Offset, Length: runs[len(runs)-1].End() - runs[0].Offset}
		actual := listEntry{segment: referenceFromRecord(a.carrier), instance: a.instance}
		return f.Part{Owner: l.owner(a), Ref: f.PartRef{Source: actual.location(), Span: span}, Runs: runs}, nil
	}
	parts, e := f.JoinParts(ctx, l.owner(head), f.Span{Length: total}, refs, load)
	if e != nil {
		return none, e
	}
	var physical []f.Span
	for _, part := range parts {
		switch part.State {
		case f.Missing:
			// An unavailable compression fragment can affect adjacent units.
			if head.flags&1 != 0 {
				return none, f.ErrGap
			}
		case f.Data:
			physical = append(physical, f.Span{Offset: part.Physical, Length: part.Length})
		}
	}
	slices.SortFunc(physical, func(a, b f.Span) int { return cmp.Compare(a.Offset, b.Offset) })
	for i := 1; i < len(physical); i++ {
		if physical[i-1].End() > physical[i].Offset {
			return none, f.ErrCorrupt
		}
	}
	head.joined = parts
	return head, nil
}
func referenceFromRecord(r *record) ref { return ref{r.number, r.seq} }

// Count unbound FILE_NAME entries individually and unresolved DATA
// streams once, even when the stream spans multiple list entries.
type listIssues struct {
	names, streams int
}

func (i listIssues) total() int { return i.names + i.streams }

// Build the same stream order on every Open. Nothing in an extension
// record can independently create an object or an authoritative alias.
func (d *disk) expand(ctx context.Context, r record) (record, listIssues, error) {
	if r.unlisted() {
		return r, listIssues{}, nil
	}
	entries, e := d.list(ctx, r)
	if e != nil {
		return record{}, listIssues{}, e
	}
	l := lookup{d: d, base: &r, cache: map[uint64]carrier{}}
	out := r
	out.attrs = nil
	var issues listIssues
	var order []string
	groups := map[string][]listEntry{}
	var standard bool
	for _, x := range entries {
		if e = ctx.Err(); e != nil {
			return record{}, listIssues{}, e
		}
		switch x.kind {
		case 0x10:
			if standard || x.start != 0 || x.name != "" || x.segment != referenceFromRecord(&r) {
				return record{}, listIssues{}, f.ErrCorrupt
			}
			if a, e := l.get(ctx, x); e != nil || a.nonresident {
				if e != nil {
					return record{}, listIssues{}, e
				}
				return record{}, listIssues{}, f.ErrCorrupt
			}
			standard = true
		case filename:
			a, e := l.get(ctx, x)
			if e != nil && !isolated(e) {
				return record{}, listIssues{}, e
			}
			if e != nil || a.nonresident || a.name != "" || a.flags != 0 || len(a.bytes) > 576 || len(out.attrs) >= 1024 {
				issues.names++
				continue
			}
			a.bytes = bytes.Clone(a.bytes)
			a.carrier = nil
			out.attrs = append(out.attrs, a)
		case dataAttr:
			if r.directory() {
				continue
			}
			if _, ok := groups[x.name]; !ok {
				order = append(order, x.name)
			}
			groups[x.name] = append(groups[x.name], x)
		}
	}
	if !standard {
		return record{}, listIssues{}, f.ErrCorrupt
	}
	for _, name := range order {
		a, e := l.stream(ctx, groups[name])
		if e != nil {
			if !isolated(e) {
				return record{}, listIssues{}, e
			}
			issues.streams++
			continue
		}
		out.attrs = append(out.attrs, a)
	}
	return out, issues, nil
}
