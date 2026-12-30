package ntfs

import (
	"context"
	"errors"
	"fmt"
	dn "github.com/zorrozou/dre/pkg/names"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.Driver = Driver{}

type disk struct {
	geometry
	m                  f.Member
	v                  f.Volume
	mftRuns            []f.Run
	chain              *tableChain
	volumeMap          *volumeBitmap
	bitmapSub          *bitmapReplacement
	systemDetail       string
	table              f.View
	count              int64
	records, allocated bitmap
	mirrorUsed         bool
	alternate          string
	system, lists      reservedRanges
	unknownMetadata    int64
	hints              map[ref][]name
	index              indexNames
	pageNames          indexNames
	pageIssues         int
	rootFiles          *rootBindings
	parents            map[uint64]record
	unavailable        int64
	firstUnavailable   int64
}

func (d *disk) read(ctx context.Context, n int64) (record, error) {
	if n < 0 || n >= d.count {
		return record{}, f.ErrRange
	}
	if n == 6 && d.bitmapSub != nil {
		return d.bitmapSub.item, ctx.Err()
	}
	b, ok, e := f.Exact(ctx, d.table, n*d.recordSize, d.recordSize)
	if e != nil {
		return record{}, e
	}
	if !ok {
		return record{}, f.ErrGap
	}
	if string(b[:4]) == "\x00\x00\x00\x00" {
		return record{}, errUnused
	}
	return parse(b, uint64(n), d.geometry)
}
func (d *disk) metadata(r record, kind uint32, id string) (f.View, error) {
	if !r.live() || r.base != 0 || !r.unlisted() {
		return nil, f.ErrCorrupt
	}
	a, found := r.find(kind)
	if !found || a.size == 0 || a.initialized != a.size || a.flags != 0 {
		return nil, f.ErrCorrupt
	}
	var runs []f.Run
	var e error
	if a.nonresident {
		runs, e = d.decodeRuns(a, d.m.ID)
	} else {
		runs, e = d.resident(r, a)
	}
	if e != nil {
		return nil, e
	}
	return d.v.Map(id, a.size, runs)
}
func (op Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return openPrimary(ctx, v, p, op, false)
}
func openPrimary(ctx context.Context, v f.Volume, p f.Probe, op Driver, mirrorBitmap bool) (f.Scanner, error) {
	d, e := primaryTables(ctx, v, p, mirrorBitmap)
	if e != nil {
		return nil, e
	}
	if e = d.directories(ctx, op); e != nil {
		return nil, e
	}
	return d, nil
}
func openTables(ctx context.Context, v f.Volume, p f.Probe) (*disk, error) {
	return primaryTables(ctx, v, p, false)
}
func primaryTables(ctx context.Context, v f.Volume, p f.Probe, mirrorBitmap bool) (*disk, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	g, probe, e := boot(ctx, m)
	if e != nil {
		return nil, e
	}
	if !probe.Matched || p != probe || probe.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	return bootstrap(ctx, v, m, g, mirrorBitmap)
}
func bootstrap(ctx context.Context, v f.Volume, m f.Member, g geometry, mirrorBitmap bool) (*disk, error) {
	d := &disk{geometry: g, m: m, v: v, parents: map[uint64]record{}, hints: map[ref][]name{}}
	var root record
	for _, off := range []int64{g.mft, g.mirror} {
		b, ok, e := f.Exact(ctx, m.View, off, g.recordSize)
		if e != nil {
			return nil, e
		}
		if !ok {
			continue
		}
		r, e := parse(b, 0, g)
		if e != nil {
			continue
		}
		var chain *tableChain
		if !r.unlisted() {
			// This path requires independent agreement of both roots. Never
			// substitute an older unlisted copy for a failed linked bootstrap.
			if off != g.mft {
				return nil, f.ErrCorrupt
			}
			chain, e = d.linkedMFT(ctx, r)
			if e != nil {
				return nil, e
			}
			r = chain.root
		} else if !r.live() || r.base != 0 {
			continue
		}
		a, ok := r.find(dataAttr)
		if !ok || !a.nonresident || a.flags != 0 || a.initialized < g.recordSize*16 || a.initialized%g.recordSize != 0 {
			continue
		}
		runs, e := g.decodeRuns(a, m.ID)
		if e != nil || len(runs) == 0 || runs[0].Physical != g.mft || runs[0].State != f.Data {
			continue
		}
		d.table, e = v.Map("mft", a.size, runs)
		if e != nil {
			continue
		}
		d.mftRuns = runs
		d.chain = chain
		d.count = a.initialized / g.recordSize
		d.mirrorUsed = off == g.mirror
		root = r
		break
	}
	if d.table == nil {
		return nil, fmt.Errorf("%w: no supported bootstrap MFT record", f.ErrCorrupt)
	}
	if d.count > 1<<24 {
		return nil, f.ErrBudget
	}
	var e error
	d.records.view, e = d.metadata(root, bitmapAttr, "record-bitmap")
	if e != nil {
		return nil, e
	}
	if d.records.view.Descriptor().Read.Length < (d.count+7)/8 {
		return nil, f.ErrCorrupt
	}
	if mirrorBitmap {
		d.bitmapSub, e = d.mirroredBitmap(ctx)
		if e != nil {
			return nil, e
		}
	}
	alloc, e := d.read(ctx, 6)
	if e != nil {
		return nil, e
	}
	if !alloc.unlisted() {
		d.volumeMap, e = d.linkedVolume(ctx, alloc)
		if e != nil {
			return nil, e
		}
		alloc = d.volumeMap.root
	}
	d.allocated.view, e = d.metadata(alloc, dataAttr, "cluster-bitmap")
	if e != nil {
		return nil, e
	}
	if d.allocated.view.Descriptor().Read.Length < (d.limit/d.cluster+7)/8 {
		return nil, f.ErrCorrupt
	}
	if d.chain != nil {
		if e = d.confirmTable(ctx); e != nil {
			return nil, e
		}
	} else if d.volumeMap != nil || d.bitmapSub != nil {
		d.systemDetail, e = d.confirmSystem(ctx)
		if e != nil {
			return nil, e
		}
	}
	return d, nil
}

var errUnused = errors.New("uninitialized record")

func isolated(e error) bool {
	return errors.Is(e, f.ErrCorrupt) || errors.Is(e, f.ErrRange) || errors.Is(e, f.ErrGap) || errors.Is(e, errUnused)
}
func issue(n int64, why string) f.Finding {
	return f.Finding{Check: "MFT record", Result: "unknown", Reason: fmt.Sprintf("record %d: %s", n, why)}
}
func (d *disk) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var batch f.Batch
	if cursor > uint64(d.count)<<16 || limit < 1 {
		return batch, f.ErrRange
	}
	if cursor == 0 && d.alternate != "" {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS backup boot", Result: "incomplete", Reason: d.alternate})
	}
	if cursor == 0 && d.bitmapSub != nil {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS bitmap mirror", Result: "incomplete", Reason: d.bitmapSub.reason})
	}
	if cursor == 0 && d.unknownMetadata > 0 {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS metadata coverage", Result: "incomplete", Reason: fmt.Sprintf("%d system records or metadata mappings could not be checked", d.unknownMetadata)})
	}
	if cursor == 0 && (d.pageIssues > 0 || d.pageNames.limited || d.pageNames.skipped > 0) {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS directory pages", Result: "incomplete", Reason: fmt.Sprintf("unverified or unsupported directories %d, hint limit %t, alias limits %d, affected hints withheld", d.pageIssues, d.pageNames.limited, d.pageNames.skipped)})
	}
	if cursor == 0 && d.index.limited {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS directory index", Result: "incomplete", Reason: "resident name hint limit exceeded, hints withheld"})
	}
	if cursor == 0 && d.index.skipped > 0 {
		batch.Issues = append(batch.Issues, f.Finding{Check: "NTFS directory index", Result: "incomplete", Reason: fmt.Sprintf("too many resident aliases for %d objects, affected hints withheld", d.index.skipped)})
	}
	if cursor == 0 && d.unavailable > 0 {
		batch.Issues = append(batch.Issues, f.Finding{Check: "MFT record bitmap", Result: "incomplete", Reason: fmt.Sprintf("%d records without readable allocation bits, first %d", d.unavailable, d.firstUnavailable)})
	}
	n := max(int64(cursor>>16), int64(24))
	attrIndex := int(cursor & 0xffff)
	if n > d.count {
		n = d.count
	}
	start := n
	note := func(why string) {
		if len(batch.Issues) < 96 {
			batch.Issues = append(batch.Issues, issue(n, why))
		}
	}
	for ; n < d.count && n < start+2048; n++ {
		if e := ctx.Err(); e != nil {
			return batch, e
		}
		r, e := d.read(ctx, n)
		if e != nil {
			if !isolated(e) {
				return batch, e
			}
			if !errors.Is(e, errUnused) {
				note(e.Error())
			}
			attrIndex = 0
			continue
		}
		if r.directory() || r.base != 0 {
			attrIndex = 0
			continue
		}
		valid, e := d.records.bit(ctx, n)
		if e != nil && !isolated(e) {
			return batch, e
		}
		if e != nil || valid != r.live() {
			note("record flag and allocation bitmap disagree")
			attrIndex = 0
			continue
		}
		listed := !r.unlisted()
		if listed {
			var rejected listIssues
			r, rejected, e = d.expand(ctx, r)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				note("attribute list unavailable or inconsistent")
				attrIndex = 0
				continue
			}
			if rejected.total() > 0 && attrIndex == 0 {
				note(fmt.Sprintf("unbound attribute list entries: filenames %d, data streams %d", rejected.names, rejected.streams))
			}
		}
		if r.seq == 0 || extended(r) {
			attrIndex = 0
			continue
		}
		links := d.links(r)
		if !listed && len(links) == 0 {
			links = d.indexLinks(r)
		}
		status := f.Deleted
		if r.live() {
			status = f.Live
		}
		for i := attrIndex; i < len(r.attrs); i++ {
			a := r.attrs[i]
			if a.kind != dataAttr {
				continue
			}
			if len(batch.Objects) >= limit {
				batch.Next = uint64(n)<<16 | uint64(i)
				return batch, nil
			}
			if a.flags&^uint16(0x8001) != 0 {
				note("encrypted or unknown stream encoding")
				continue
			}
			runs, e := d.fileRuns(ctx, r, a)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				note("unusable stream mapping")
				continue
			}
			key := f.Key{Volume: d.id, Object: strconv.FormatInt(n, 10), Generation: strconv.Itoa(int(r.seq)), Stream: a.name}
			form := "resident"
			if a.nonresident {
				form = "nonresident"
			}
			proof := []f.Finding{{Check: "file record", Result: status, Reason: "multi-sector fixup, attribute bounds and MFT bitmap agree"}, {Check: "stream", Result: form, Reason: fmt.Sprintf("size %d, initialized %d", a.size, a.initialized)}}
			if a.proof != "" {
				proof = append(proof, f.Finding{Check: "NTFS attribute list", Result: "referenced", Reason: a.proof})
			}
			if a.flags&1 != 0 && a.nonresident {
				proof = append(proof, f.Finding{Check: "NTFS compression", Result: "LZNT1", Reason: "16-cluster units, allocated input checked against volume bitmap, no independent data checksum"})
			}
			if d.chain != nil {
				proof = append(proof, f.Finding{Check: "MFT attribute list", Result: "corroborated", Reason: fmt.Sprintf("%d MFT data segments, %s list, linked records located within verified prefixes, record and allocation bitmaps checked", d.chain.dataSegments, d.chain.listKind())})
				if d.chain.packed > 0 {
					proof = append(proof, f.Finding{Check: "MFT shared extensions", Result: "corroborated", Reason: fmt.Sprintf("%d paired records, %d unique extension slots, separate DATA and BITMAP instances checked before use", d.chain.packed, len(d.chain.slots))})
				}
				if d.chain.bitmapLinks > 0 {
					proof = append(proof, f.Finding{Check: "MFT record bitmap", Result: "corroborated",
						Reason: fmt.Sprintf("bitmap segments %d, linked records %d, complete allocation checked", d.chain.bitmapSegments, d.chain.bitmapLinks)})
				}
			}
			if d.bitmapSub != nil {
				proof = append(proof, f.Finding{Check: "NTFS bitmap mirror", Result: "corroborated", Reason: d.bitmapSub.reason + ", " + d.systemDetail})
			}
			if d.volumeMap != nil {
				proof = append(proof, f.Finding{Check: "NTFS volume bitmap", Result: "corroborated", Reason: d.volumeMap.evidence()})
			}
			if d.alternate != "" {
				proof = append(proof, f.Finding{Check: "NTFS backup boot", Result: "corroborated", Reason: d.alternate})
			}
			if d.mirrorUsed {
				proof = append(proof, f.Finding{Check: "bootstrap", Result: "mirror", Reason: "MFT bootstrap used the mirror record"})
			}
			if !valid && a.nonresident {
				proof = append(proof, f.Finding{Check: "historical ownership", Result: "unknown", Reason: "currently free clusters can have been modified after deletion"})
			}
			batch.Objects = append(batch.Objects, f.Object{Key: key, Status: status, Size: a.size, Runs: runs, Links: links, Evidence: proof})
		}
		attrIndex = 0
	}
	batch.Next = uint64(n) << 16
	batch.Done = n >= d.count
	return batch, nil
}

type ref struct {
	index uint64
	seq   uint16
}

func reference(x uint64) ref { return ref{x & 0xffffffffffff, uint16(x >> 48)} }

type name struct {
	parent ref
	raw    string
}

func parseName(b []byte) (name, bool) {
	if len(b) < 66 || b[64] == 0 || b[65] > 3 || 66+int(b[64])*2 > len(b) {
		return name{}, false
	}
	raw := string(b[66 : 66+int(b[64])*2])
	_, ok := (dn.Path{}).Append(raw, dn.UTF16LE)
	return name{reference(u64(b, 0)), raw}, ok
}
func names(r record) []name {
	var out []name
	for _, a := range r.attrs {
		if a.kind != filename || a.nonresident {
			continue
		}
		if n, ok := parseName(a.bytes); ok {
			out = append(out, n)
		}
	}
	return out
}
func (d *disk) directories(ctx context.Context, op Driver) error {
	pages := op.directoryPages || op.rootPages
	var claims pageClaims
	if op.rootPages {
		d.rootFiles = new(rootBindings)
	}
	if e := d.reserveSystem(ctx); e != nil {
		return e
	}
	// Scan the MFT allocation bitmap first. Only live directories can prove a
	// parent. Index entries in record slack are retained strictly as hints.
	var saved int64
	var listed []uint64
	for i := int64(5); i < d.count; i++ {
		if i%256 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		ok, e := d.records.bit(ctx, i)
		if errors.Is(e, f.ErrGap) {
			if d.unavailable == 0 {
				d.firstUnavailable = i
			}
			d.unavailable++
			continue
		}
		if e != nil {
			return e
		}
		if !ok {
			continue
		}
		r, e := d.read(ctx, i)
		if e != nil {
			if isolated(e) {
				if pages && i >= 16 {
					claims.unknown = true
				}
				continue
			}
			return e
		}
		if i >= 16 {
			if pages {
				claims.observe(d, r)
			}
			if e = d.reserveRecord(ctx, r); e != nil {
				return e
			}
		}
		if !r.directory() || !r.live() || r.seq == 0 || r.base != 0 {
			continue
		}
		if !r.unlisted() {
			listed = append(listed, r.number)
		}
		saved += int64(len(r.bytes))
		if saved > 64<<20 {
			return f.ErrBudget
		}
		d.parents[r.number] = r
		if r.unlisted() {
			d.collectNames(r)
			d.directoryHints(r)
		}
	}

	// A list can refer to metadata anywhere on the volume. Defer all
	// lookups until both interval sets have been sorted and coalesced.
	if pages {
		claims.seal(d)
	}
	d.system.normalize()
	d.lists.normalize()
	for _, id := range listed {
		if e := ctx.Err(); e != nil {
			return e
		}
		r, _, e := d.expand(ctx, d.parents[id])
		if e != nil {
			if !isolated(e) {
				return e
			}
			delete(d.parents, id)
			d.unknownMetadata++
			continue
		}
		for _, a := range r.attrs {
			saved += int64(len(a.bytes))
		}
		if saved > 64<<20 {
			return f.ErrBudget
		}
		d.parents[id] = r
		d.directoryHints(r)
	}
	if pages {
		return d.collectPages(ctx, &claims, op)
	}
	return nil
}

func (d *disk) directoryHints(r record) {
	for at := (r.used + 7) &^ 7; at+82 <= len(r.bytes); at += 8 {
		b := r.bytes[at:]
		id := reference(u64(b, 0))
		n, k := int(u16(b, 8)), int(u16(b, 10))
		if id.index < 24 || id.index >= uint64(d.count) || id.seq == 0 || n < 82 || n%8 != 0 || n > len(b) || k < 66 || 16+k > n || u16(b, 12)&^uint16(1) != 0 {
			continue
		}
		name, ok := parseName(b[16 : 16+k])
		if ok && name.parent == (ref{r.number, r.seq}) && len(d.hints[id]) < 128 {
			d.hints[id] = append(d.hints[id], name)
		}
	}
}

func (d *disk) path(n name) (dn.Path, bool) {
	base, _ := (dn.Path{}).Append(n.raw, dn.UTF16LE)
	chain := []string{n.raw}
	seen := f.NewWalkGuard(128)
	for {
		dir, ok := d.parents[n.parent.index]
		if !ok || dir.seq != n.parent.seq || seen.Visit(dir.number) != nil {
			return base, false
		}
		if dir.number == 5 {
			break
		}
		list := names(dir)
		if len(list) == 0 {
			return base, false
		}
		n = list[0]
		chain = append(chain, n.raw)
	}
	var full dn.Path
	for i := len(chain) - 1; i >= 0; i-- {
		var ok bool
		full, ok = full.Append(chain[i], dn.UTF16LE)
		if !ok {
			return base, false
		}
	}
	return full, true
}
func (d *disk) links(r record) []f.Link {
	var out []f.Link
	seen := map[dn.Path]bool{}
	add := func(n name, slack bool) {
		full, ok := d.path(n)
		if seen[full] || full.String() == "" {
			return
		}
		seen[full] = true
		state := f.Visible
		if !r.live() {
			state = f.Deleted
		}
		why := "parent references and record sequences verified to root"
		if !ok {
			why = "ancestor absent or sequence changed"
			state = f.Unknown
		}
		if slack {
			why = "directory record slack, previous alias only"
		}
		out = append(out, f.Named(f.Link{Parent: fmt.Sprintf("%d-%d", n.parent.index, n.parent.seq), Proven: ok && !slack, Visibility: state, Reason: why}, full))
	}
	for _, n := range names(r) {
		add(n, false)
	}
	if !r.live() {
		for _, n := range d.hints[ref{r.number, r.seq}] {
			add(n, true)
		}
	}
	return out
}

func (Driver) Features() f.Features {
	return f.Features{Live: true, Deleted: true, Codecs: []string{"lznt1"}}
}
