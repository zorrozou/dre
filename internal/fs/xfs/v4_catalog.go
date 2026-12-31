package xfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

var _ f.DirectoryInspectionMethod = survivingDriver{}

type v4DirectoryInspector struct {
	folders   bool
	cfg       Driver
	untracked bool
}

func (d survivingDriver) DirectoryInspector() f.DirectoryInspector {
	if !d.v4Owners || !d.v4Primary || !d.v4 || !d.surviving || !d.backup || d.truncated || d.knownStride != 0 {
		return nil
	}
	return v4DirectoryInspector{cfg: d.Driver}
}

type v4DirectoryRef struct {
	mapping *v4DirMap
	number  uint64
	sum     [sha256.Size]byte
}

type v4Catalog struct {
	folders   bool
	untracked bool
	links     *v4FolderLinks
	d         *disk
	options   f.DirectoryOptions
	report    *f.DirectoryReport
}

func (v v4DirectoryInspector) InspectDirectoryParents(ctx context.Context, vol f.Volume, p f.Probe, opt f.DirectoryOptions, history bool) (f.DirectoryReport, error) {
	if history || opt.IncludeLive {
		return f.DirectoryReport{}, f.ErrRange
	}
	v.folders = true
	opt.IncludeLive = true
	return v.InspectDirectories(ctx, vol, p, opt)
}

func (v v4DirectoryInspector) InspectDirectories(ctx context.Context, vol f.Volume, p f.Probe, opt f.DirectoryOptions) (f.DirectoryReport, error) {
	var empty f.DirectoryReport
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	m, e := vol.Single()
	if e != nil || m.ID != "data" || m.Role != "data" || m.View == nil || !m.View.Descriptor().Read.Contains(f.Span{Length: m.Size}) ||
		opt.Limit < 1 || opt.Limit > 32768 {
		return empty, f.ErrRange
	}
	g, checked, e := v.cfg.geometryFor(ctx, vol, m)
	if e != nil {
		return empty, e
	}
	if !v.cfg.v4Owners || !g.v4 || !p.Matched || p.Unsupported != "" || checked != p || g.blocks*g.block != m.Size || int64(len(g.remaining)) != g.ags {
		return empty, f.ErrCorrupt
	}
	out := f.DirectoryReport{Driver: v.cfg.Spec(), Probe: p, Volume: p.VolumeID, BlockSize: g.block, Status: "partial"}
	d := &disk{geometry: g, m: m, vol: vol, groups: make([]ag, g.ags), secondary: true}
	s := scanner{d: d}
	if e = s.loadGroups(ctx, false); e != nil {
		return empty, e
	}
	c := v4Catalog{folders: v.folders, d: d, report: &out, options: opt, untracked: v.untracked}
	var dirs []v4DirectoryRef
	var captured, recorded int
	detail, e := d.visitV4Owners(ctx, func(n uint64, b []byte, m *v4DirMap) error {
		if len(dirs) >= opt.Limit {
			return f.ErrBudget
		}
		if m != nil {
			captured += len(m.records)
			if captured > 4<<20 {
				return f.ErrBudget
			}
			recorded += len(m.pages)
			if recorded > opt.Limit {
				return f.ErrBudget
			}
		}
		dirs = append(dirs, v4DirectoryRef{m, n, sha256.Sum256(b)})
		return nil
	})
	if e != nil {
		if !isolated(e) {
			return empty, e
		}
		c.note("ownership not corroborated: " + detail)
		return out, ctx.Err()
	}
	out.Issues = append(out.Issues, f.Finding{Check: "XFS V4 ownership", Result: "corroborated", Reason: detail})
	c.note("current directories only, no metadata CRC or log replay; unused slot names do not establish historic identity, generation, paths or content")
	if v.untracked {
		c.note("untracked names have no indexed inode slot; the computed record block is currently free, with no corroborated record, identity or contents")
	}
	if opt.IncludeLive {
		c.links = newV4FolderLinks(dirs)
	}
	mappingPages := 0
	for _, ref := range dirs {
		if e := ctx.Err(); e != nil {
			return empty, e
		}
		pages, rows, err := c.one(ctx, ref)
		if err != nil {
			if !isolated(err) {
				return empty, err
			}
			c.note(fmt.Sprintf("inode %d lacks a complete short, block, leaf or node directory and parent", ref.number))
			out.Unmatched++
			continue
		}
		if len(pages) > 0 && pages[0].Mapping != nil {
			mappingPages += len(pages[0].Mapping.Blocks)
		}
		if len(pages) > 0 && pages[0].Node != nil {
			mappingPages += 1 + len(pages[0].Node.MoreFree) + len(pages[0].Node.Leaves) + len(pages[0].Node.Branches)
		}
		if mappingPages+len(out.Entries)+len(out.Pages)+len(pages)+len(rows) > opt.Limit {
			return empty, f.ErrBudget
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Page != rows[j].Page {
				return rows[i].Page < rows[j].Page
			}
			return rows[i].Offset < rows[j].Offset
		})
		for i := range rows {
			rows[i].Page += len(out.Pages)
		}
		out.Pages = append(out.Pages, pages...)
		out.Entries = append(out.Entries, rows...)
	}
	if e := c.includeFolderLinks(ctx, mappingPages); e != nil {
		return empty, e
	}
	return out, ctx.Err()
}

func (c *v4Catalog) note(why string) {
	if len(c.report.Issues) < 96 {
		c.report.Issues = append(c.report.Issues, f.Finding{Check: "XFS V4 directory observations", Result: "incomplete", Reason: why})
	}
}

func v4ID(n uint64) string { return strconv.FormatUint(n, 10) }

// The census has already rejected unknown and overlapping mappings.
// Re-read the actual owner and require byte identity before using its
// directory data pointer. These observations do not call v4Terminal.
func (c *v4Catalog) one(ctx context.Context, ref v4DirectoryRef) ([]f.DirectoryPage, []f.DirectoryEntry, error) {
	d, n := c.d, ref.number
	var empty []f.DirectoryPage
	off, err := d.inodeOffset(n)
	if err != nil {
		return empty, nil, err
	}
	b, err := d.read(ctx, off, d.inodeSize)
	if err != nil {
		return empty, nil, err
	}
	if sha256.Sum256(b) != ref.sum {
		return empty, nil, f.ErrCorrupt
	}
	in, err := decodeV2(b, n, be)
	if err != nil || in.mode != directory || in.links == 0 || len(b) < 100 {
		return empty, nil, f.ErrCorrupt
	}
	end := len(b)
	if b[82] != 0 {
		end = 100 + int(b[82])*8
	}
	if end > len(b) {
		return empty, nil, f.ErrCorrupt
	}
	in.body = b[100:end]
	p := f.DirectoryPage{
		Owner: v4ID(n), Generation: v4ID(uint64(in.gen)), State: "active", Checksum: "unavailable",
		InodeRecord: &f.Span{Offset: off, Length: d.inodeSize},
	}
	var parent uint64
	var rows []entry
	var block v4Directory
	var raw []byte
	switch in.format {
	case local:
		rows, parent, err = d.short(in)
		if err != nil {
			return empty, nil, err
		}
		p.Kind = "short"
		p.Span = f.Span{Offset: off + 100, Length: in.size}
	case btree:
		if ref.mapping == nil {
			return empty, nil, f.ErrGap
		}
		if e := ref.mapping.recheck(ctx, d, in.count); e != nil {
			return empty, nil, e
		}
		in.body = ref.mapping.records
		pages, rows, e := c.leaf(ctx, in, p)
		if e != nil {
			return empty, nil, e
		}
		if len(pages) == 0 {
			return empty, nil, f.ErrCorrupt
		}
		pages[0].Mapping = &f.DirectoryMapping{Blocks: ref.mapping.pages}
		for j := range pages {
			pages[j].Leaf.MappingPages = len(ref.mapping.pages)
		}
		return pages, rows, nil
	case extents:
		if in.count > 1 {
			return c.leaf(ctx, in, p)
		}
		if in.count != 1 || in.size != d.dirBlock || d.dirBlock < 512 || d.dirBlock > 65536 {
			return empty, nil, f.ErrGap
		}
		x, e := d.extent(in.body)
		if e != nil || x.logical != 0 || x.unwritten || x.length*d.block != d.dirBlock {
			return empty, nil, f.ErrCorrupt
		}
		id, at := x.physical/d.agblocks, x.physical%d.agblocks
		if boundary, reserved := d.groups[id].boundary(at, at+x.length); !reserved || boundary != at+x.length {
			return empty, nil, f.ErrCorrupt
		}
		p.Kind = "block"
		p.Span = f.Span{Offset: x.physical * d.block, Length: d.dirBlock}
		raw, e = d.read(ctx, p.Offset, p.Length)
		if e != nil {
			return empty, nil, e
		}
		parent = u64(raw, 32)
		block, e = d.walkV4Directory(ctx, func(at, length int64) ([]byte, error) {
			if !(f.Span{Length: p.Length}).Contains(f.Span{Offset: at, Length: length}) {
				return nil, f.ErrRange
			}
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			return raw[at : at+length], nil
		}, n, parent)
		if e != nil {
			return empty, nil, e
		}
		rows = block.rows
	default:
		return empty, nil, f.ErrGap
	}
	if (parent == n) != (n == d.root) {
		return empty, nil, f.ErrCorrupt
	}
	category, e := d.catalogKind(ctx, parent)
	if e != nil {
		return empty, nil, e
	}
	if category != 2 {
		return empty, nil, f.ErrCorrupt
	}
	p.Parent = v4ID(parent)
	out, e := c.visible(ctx, in, p, rows, n, parent)
	if e != nil {
		return empty, nil, e
	}
	if in.format != local {
		old, e := c.slack(ctx, p, block, raw)
		if e != nil {
			return empty, nil, e
		}
		out = append(out, old...)
	}
	return []f.DirectoryPage{p}, out, nil
}

func (c *v4Catalog) visible(ctx context.Context, in inode, p f.DirectoryPage, rows []entry, n, parent uint64) ([]f.DirectoryEntry, error) {
	d := c.d
	var out []f.DirectoryEntry
	width := 4
	if in.format == local && in.body[1] != 0 {
		width = 8
	}
	trail := int64(2 + width)
	used := make(map[string]bool)
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.number == n || r.number == parent || r.name == "." || r.name == ".." || used[r.name] || r.kind > 8 {
			return nil, f.ErrCorrupt
		}
		used[r.name] = true
		var at int64
		slot := &f.DirectorySlot{}
		if in.format == local {
			size := int64(3 + len(r.name) + width)
			if d.ftype {
				size++
			}
			at = p.Offset + trail
			slot.Length, slot.ObjectBytes = size, width
			trail += size
		} else {
			at = p.Offset + int64(r.slot)*8
			tag := at
			slot.Length, slot.ObjectBytes = d.v4EntrySize(len(r.name)), 8
			slot.NameHash = fmt.Sprintf("%08x", directoryHash(r.name))
			slot.TagOffset = &tag
		}
		if !c.options.IncludeLive {
			continue
		}
		// The owner audit already identified every directory. Suppress
		// ordinary files before any extra record lookup and before accounting
		// the report budget. Do not trust an unverified directory type byte.
		if c.folders && (c.links == nil || !c.links.owners[r.number]) {
			c.report.Suppressed++
			continue
		}
		kind, e := d.catalogKind(ctx, r.number)
		if e != nil {
			if !isolated(e) {
				return nil, e
			}
			c.report.Suppressed++
			continue
		}
		if kind == 0 || c.folders && kind != 2 || r.kind != 0 && r.kind != kind {
			c.report.Suppressed++
			continue
		}
		r.kind = kind
		if row, ok := v4Observation(r, at, slot); ok {
			out = append(out, row)
		} else {
			c.report.Suppressed++
		}
	}
	if in.format == local {
		if trail != in.size {
			return nil, f.ErrCorrupt
		}
	}
	return out, nil
}

func (d *disk) catalogKind(ctx context.Context, n uint64) (byte, error) {
	if n == 0 || !d.allocated(n) || n == u64(d.v4OwnerSB, 64) || n == u64(d.v4OwnerSB, 72) {
		return 0, f.ErrCorrupt
	}
	at, e := d.inodeOffset(n)
	if e != nil {
		return 0, e
	}
	b, e := d.read(ctx, at, 100)
	if e != nil {
		return 0, e
	}
	if u16(b, 0) != 0x494e || b[4] != 2 || u32(b, 16) == 0 || u32(b, 96) != math.MaxUint32 {
		return 0, f.ErrCorrupt
	}
	switch u16(b, 2) & 0xf000 {
	case regular:
		return 1, nil
	case directory:
		return 2, nil
	}
	return 0, f.ErrGap
}

func v4Observation(r entry, at int64, slot *f.DirectorySlot) (f.DirectoryEntry, bool) {
	path, ok := (names.Path{}).Child(r.name)
	if !ok {
		return f.DirectoryEntry{}, false
	}
	kind := "unknown"
	if r.kind == 1 {
		kind = "file"
	} else if r.kind == 2 {
		kind = "directory"
	} else if r.kind != 0 {
		return f.DirectoryEntry{}, false
	}
	x := f.DirectoryEntry{Offset: at, Slot: slot, Object: v4ID(r.number), Kind: kind, Evidence: "row",
		Target: "allocated", NameHex: hex.EncodeToString([]byte(r.name)), Display: path.String()}
	if slot.Unused != nil {
		x.Evidence = "slack"
		x.Target = "deleted"
	}
	return x, true
}

// A free prefix replaces four bytes of the former inode number. Restrict
// that inference to geometries in which no number can exceed 32 bits.
// Interior slots must retain the full number. Do not try every byte in a
// free region, or look for another record after losing its boundaries.
func (g geometry) shortV4IDs() bool {
	return g.ags > 0 && g.agbits <= 32 && g.inobits <= 32 && uint(bits.Len64(uint64(g.ags-1)))+g.agbits+g.inobits <= 32
}

func (c *v4Catalog) slack(ctx context.Context, p f.DirectoryPage, b v4Directory, raw []byte) ([]f.DirectoryEntry, error) {
	counts := make(map[uint32]int)
	pending, e := c.collectSlack(ctx, p, b, raw, counts)
	if e != nil {
		return nil, e
	}
	return c.uniqueSlack(pending, counts)
}

func (c *v4Catalog) collectSlack(ctx context.Context, p f.DirectoryPage, b v4Directory, raw []byte, counts map[uint32]int) ([]f.DirectoryEntry, error) {
	d := c.d
	if p.Length != int64(len(raw)) || p.Length != d.dirBlock || !p.Span.Valid() {
		return nil, f.ErrCorrupt
	}
	active := map[uint64]bool{}
	for _, row := range b.rows {
		active[row.number] = true
	}
	var pending []f.DirectoryEntry

	for _, gap := range b.unused {
		u := f.Span{Offset: p.Offset + gap.first, Length: gap.end - gap.first}
		if gap.first < 16 || (p.Leaf == nil || p.Leaf.Ordinal == 0) && gap.first < 48 || gap.end > p.Length || gap.first >= gap.end {
			return nil, f.ErrCorrupt
		}
		for at := gap.first; gap.end-at >= 16; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			m := raw[at:gap.end]
			n := int(m[8])
			size := d.v4EntrySize(n)
			if n == 0 || size > gap.end-at {
				break
			}
			tag := int64(u16(m, int(size-2)))
			if tag != gap.first && tag != at {
				break
			}
			name := string(m[9 : 9+n])
			h := directoryHash(name)
			width := 8
			number := u64(m, 0)
			if at == gap.first {
				number = uint64(u32(m, 4))
				width = 4
			}
			kind := byte(0)
			if d.ftype {
				kind = m[9+n]
			}
			start := at
			at += size
			if !b.stale[h] {
				continue
			}
			if b.leaves[h] != 1 {
				c.report.Suppressed++
				continue
			}
			counts[h]++
			valid, free := d.slot(number)
			var untracked *f.Span
			if !valid && c.untracked && p.Kind == "leaf-data" {
				untracked = d.untrackedV4Record(number)
			}
			if number == 0 || ((!valid || !free) && untracked == nil) || active[number] || width == 4 && !d.shortV4IDs() || kind > 2 {
				c.report.Suppressed++
				continue
			}
			offset := p.Offset + tag
			slot := &f.DirectorySlot{
				Length: size, Unused: &u, ObjectBytes: width, NameHash: fmt.Sprintf("%08x", h), TagOffset: &offset,
			}
			row, ok := v4Observation(entry{name: name, number: number, kind: kind}, p.Offset+start, slot)
			if !ok {
				c.report.Suppressed++
				continue
			}
			if untracked != nil {
				row.Target = "untracked"
				row.Slot.UntrackedRecord = untracked
			}
			pending = append(pending, row)
		}
	}
	return pending, nil
}

func (c *v4Catalog) uniqueSlack(pending []f.DirectoryEntry, counts map[uint32]int) ([]f.DirectoryEntry, error) {
	out := pending[:0]
	for _, row := range pending {
		data, e := hex.DecodeString(row.NameHex)
		if e != nil {
			return nil, f.ErrCorrupt
		}
		if counts[directoryHash(string(data))] == 1 {
			out = append(out, row)
		} else {
			c.report.Suppressed++
		}
	}
	return out, nil
}
