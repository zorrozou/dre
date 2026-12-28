package ext4

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/zorrozou/dre/internal/fs/ext4/fast"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// One file may have several names and one inode number may have
// several independent lifetimes. Neither is a stable lookup key alone.
type fastVersion struct {
	in   inode
	tags []fast.Record
}

type fastFile struct {
	versions          []fastVersion
	updates           int
	base, latest      inode
	first, last, dead uint32
	count             int
	deleted           names.Path
	edits             []fast.Record
	conflict          bool
}
type fastStep struct {
	lastRecord int64
	file       *fastFile
	raw        *inode
	tags       []fast.Record
	created    bool
}
type fastScan struct {
	damaged       map[uint32]bool
	priorIDs      map[uint32]bool
	blocked       map[uint32]string
	r             *replayState
	s             *scanner
	stream        fast.Stream
	active        map[uint32]*fastFile
	used          map[lifetimeKey]bool
	root          map[string]uint32
	completed     []*fastFile
	claims        []fastClaim
	blocksChecked int64
}
type lifetimeKey struct{ num, gen uint32 }

func (r *replayState) fastFiles(ctx context.Context, s *scanner, t *extentTarget) (f.Scanner, error) {
	d := s.d
	if r.window == nil || d.lastOrphan != 0 || len(s.orphans) != 0 {
		return nil, f.ErrCorrupt
	}
	data, e := fast.Read(ctx, r.h.view, d.block, d.inodeSize, *r.window)
	if e != nil {
		return nil, e
	}
	x := fastScan{r: r, s: s, stream: data, damaged: map[uint32]bool{}, priorIDs: map[uint32]bool{}, blocked: map[uint32]string{}, active: map[uint32]*fastFile{}, used: map[lifetimeKey]bool{}, root: map[string]uint32{}}
	for n, links := range s.links {
		for _, l := range links {
			if !l.Proven || l.Parent != "2" {
				continue
			}
			if x.root[l.Path] != 0 {
				return nil, f.ErrCorrupt
			}
			x.root[l.Path] = n
		}
	}
	for _, g := range data.Groups {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if e := x.group(ctx, g); e != nil {
			return nil, fmt.Errorf("sealed group ending at %d: %w", g.Last, e)
		}
	}
	x.ownership()
	if e := x.checkEarlier(ctx); e != nil {
		return nil, e
	}
	return x.deliver(ctx, t)
}

func (x *fastScan) prior(ctx context.Context, n uint32) (*fastFile, error) {
	d := x.s.d
	if int64(n) < d.firstInode || int64(n) > d.inodes || n == d.orphanFile || slices.Contains(d.reserved, n) {
		return nil, f.ErrCorrupt
	}
	if p, ok := x.active[n]; ok {
		return p, nil
	}
	i := int64(n) - 1
	used, e := d.allocation(ctx, i/d.ipg, i%d.ipg, true)
	if e != nil {
		return nil, e
	}
	if !used {
		for _, l := range x.s.links[n] {
			if l.Proven {
				return nil, f.ErrCorrupt
			}
		}
		x.active[n] = nil
		return nil, nil
	}
	x.priorIDs[n] = true
	in, e := d.inodeAt(ctx, int64(n))
	if e != nil {
		return nil, e
	}
	if !fastRegular(in) {
		return nil, f.ErrCorrupt
	}
	p := &fastFile{base: in, latest: in, count: int(in.links)}
	x.used[lifetimeKey{n, in.gen}] = true
	x.active[n] = p
	return p, nil
}

func fastRegular(in inode) bool {
	mode := in.flags & (extentFlag | inlineFlag)
	return in.kind == modeFile && in.links > 0 && in.dtime == 0 && in.flags&(encryptedFlag|eaInodeFlag|4|0x100000) == 0 &&
		(mode == inlineFlag || mode == extentFlag) && in.size >= 0 && in.size <= 1<<50 && identity(in).matches(in)
}

func (x *fastScan) recorded(n uint32, r fast.Record) (inode, error) {
	b := r.Value[4:]
	d := x.s.d
	loc, e := logPhysical(x.r.h.mapping, r.Offset+4, int64(len(b)))
	if e != nil {
		return inode{}, e
	}
	if len(b) < 152 || u16(b, 128) < 24 || u16(b, 128)%4 != 0 || int(u16(b, 128))+128 > len(b) {
		return inode{}, f.ErrCorrupt
	}
	// Older kernels store only the base and extra inode fields. Do not
	// invent bytes outside that range or verify a whole-slot checksum on it.
	var in inode
	if int64(len(b)) == d.inodeSize {
		in, e = d.decodeInode(int64(n), loc, b)
		if e != nil {
			return inode{}, e
		}
	} else {
		if int(u16(b, 128))+128 != len(b) {
			return inode{}, f.ErrCorrupt
		}
		in = inode{num: n, loc: loc, kind: u16(b, 0) & 0xf000, links: u16(b, 26), dtime: u32(b, 20), flags: u32(b, 32), gen: u32(b, 100), bytes: b, size: int64(u32(b, 4)) | int64(u32(b, 108))<<32}
		in.seed = numbered(numbered(d.seed, n), in.gen)
	}
	if !fastRegular(in) {
		return inode{}, f.ErrCorrupt
	}
	return in, nil
}

func (x *fastScan) group(ctx context.Context, g fast.Group) error {
	steps := map[uint32]*fastStep{}
	var order []uint32
	for _, r := range g.Records {
		if e := ctx.Err(); e != nil {
			return e
		}
		n := u32(r.Value, 0)
		entry := r.Kind == fast.Create || r.Kind == fast.Link || r.Kind == fast.Unlink
		var path names.Path
		if entry {
			n = u32(r.Value, 4)
			var ok bool
			path, ok = (names.Path{}).Child(string(r.Value[8:]))
			if !ok || !path.Exact() {
				return f.ErrCorrupt
			}
		}
		if x.blocked[n] != "" {
			if r.Kind == fast.Add || r.Kind == fast.Delete {
				return f.ErrCorrupt
			}
			continue
		}
		step := steps[n]
		if step == nil {
			p, e := x.prior(ctx, n)
			if e != nil {
				if x.priorIDs[n] && isolated(e) && entry && r.Kind == fast.Unlink {
					x.damaged[n] = true
					x.blocked[n] = "invalid earlier inode"
					continue
				}
				return fmt.Errorf("ordinary slot %d: %w", n, e)
			}
			step = &fastStep{file: p}
			steps[n] = step
			order = append(order, n)
		}
		if entry && u32(r.Value, 0) != 2 {
			if r.Kind != fast.Unlink || !x.priorIDs[n] {
				return fmt.Errorf("non-root fast entry: %w", f.ErrCorrupt)
			}
			x.blocked[n] = "different parent for earlier unlink"
			continue
		}
		switch r.Kind {
		case fast.Inode:
			in, e := x.recorded(n, r)
			if e != nil {
				if x.priorIDs[n] && isolated(e) {
					x.blocked[n] = "bad inode record in fast update"
					continue
				}
				return fmt.Errorf("recorded inode %d: %w", n, e)
			}
			if step.raw != nil && !bytes.Equal(in.bytes, step.raw.bytes) {
				return f.ErrCorrupt
			}
			step.raw = &in
			step.lastRecord = r.Offset
		case fast.Add, fast.Delete:
			step.tags = append(step.tags, r)
		case fast.Create:
			if step.file != nil || step.raw == nil || x.root[path.String()] != 0 || x.used[lifetimeKey{n, step.raw.gen}] {
				return f.ErrCorrupt
			}
			step.created = true
			step.file = &fastFile{latest: *step.raw, count: 1, first: g.First}
			x.used[lifetimeKey{n, step.raw.gen}] = true
			x.active[n] = step.file
			x.root[path.String()] = n
		case fast.Link:
			if step.file == nil || step.file.count <= 0 || x.root[path.String()] != 0 {
				return f.ErrCorrupt
			}
			step.file.count++
			x.root[path.String()] = n
		case fast.Unlink:
			if step.file == nil || step.file.count <= 0 || x.root[path.String()] != n {
				if x.priorIDs[n] {
					x.blocked[n] = "unmatched unlink of earlier file"
					continue
				}
				return fmt.Errorf("unmatched unlink for %d: %w", n, f.ErrCorrupt)
			}
			delete(x.root, path.String())
			step.file.count--
			if step.file.count == 0 {
				step.file.deleted = path
			}
		default:
			return f.ErrCorrupt
		}
	}
	for _, n := range order {
		step := steps[n]
		p := step.file
		if p == nil {
			if x.priorIDs[n] && len(step.tags) == 0 {
				x.blocked[n] = "unexpected record after final unlink"
				continue
			}
			return f.ErrCorrupt
		}
		for _, tag := range step.tags {
			if tag.Kind == fast.Add {
				start, length := fastPhysical(tag)
				if start < 1 || length < 1 || start > x.s.d.blocks-length {
					return f.ErrCorrupt
				}
				x.claims = append(x.claims, fastClaim{start, start + length, p})
			}
		}
		if len(step.tags) > 0 && (step.raw == nil || step.tags[len(step.tags)-1].Offset > step.lastRecord) {
			if p.base.num == 0 {
				return f.ErrCorrupt
			}
			x.blocked[n] = "no closing inode for range edits"
			continue
		}
		if step.raw != nil {
			if !identity(p.latest).matches(*step.raw) || int(step.raw.links) != p.count {
				if p.base.num == 0 {
					return fmt.Errorf("identity or links for %d: %w", n, f.ErrCorrupt)
				}
				x.blocked[n] = "changed generation, birth or link count"
				continue
			}
			if p.base.num != 0 {
				if e := x.rewrite(p, *step.raw, step.tags); e != nil {
					if !isolated(e) {
						return e
					}
					x.blocked[n] = "unverified fast-commit update"
					continue
				}
			}
			p.latest = *step.raw
			p.last = g.Last
			p.updates++
			p.edits = append(p.edits, step.tags...)
		}
		if p.count == 0 {
			if step.created || p.deleted.String() == "" || len(x.completed) >= 4096 {
				return f.ErrCorrupt
			}
			p.dead = g.Last
			x.active[n] = nil
			x.completed = append(x.completed, p)
		}
	}
	return nil
}

func (x *fastScan) deliver(ctx context.Context, t *extentTarget) (f.Scanner, error) {
	list := &f.ObjectList{}
	for _, n := range slices.Sorted(maps.Keys(x.blocked)) {
		if len(list.Issues) < 100 {
			list.Issues = append(list.Issues, note(n, x.blocked[n]))
		}
	}
	if x.r.proof.Result == "warning" {
		list.Issues = append(list.Issues, x.r.proof)
	}
	if x.stream.Stop != "" {
		list.Issues = append(list.Issues, f.Finding{Check: "ext4 fast commit", Result: "incomplete", Reason: "retained sealed prefix only: " + x.stream.Stop})
	}
	for _, p := range x.completed {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		in := p.latest
		if x.blocked[in.num] != "" {
			continue
		}
		if t != nil && (in.num != t.num || in.gen != t.generation || in.size != t.File.Size || in.flags&extentFlag == 0) {
			continue
		}
		obj, e := x.file(ctx, p, t != nil)
		if e != nil {
			if !isolated(e) {
				return nil, e
			}
			if len(list.Issues) < 120 {
				list.Issues = append(list.Issues, note(in.num, "unverified fast-commit layout: "+e.Error()))
			}
			continue
		}
		if t != nil {
			obj.RequireDigest = true
			verify := extentSearch{vol: x.s.vol, want: t.File}
			ok, e := verify.try(ctx, &obj, obj.Runs, "fast commit", false)
			if e != nil {
				return nil, e
			}
			if !ok {
				continue
			}
		}
		list.Objects = append(list.Objects, obj)
	}
	if t != nil && len(list.Objects) != 1 {
		list.Objects = nil
		list.Issues = append(list.Issues, f.Finding{Check: "expected extent", Result: "unavailable", Reason: "no unique released fast-commit extent with matching identity, size and SHA-256"})
	}
	return list, nil
}

func (x *fastScan) file(ctx context.Context, p *fastFile, targeted bool) (f.Object, error) {
	d := x.s.d
	in := p.latest
	var obj f.Object
	if p.conflict {
		return obj, fmt.Errorf("overlapping fast-commit reservations: %w", f.ErrCorrupt)
	}
	if p.base.num != 0 {
		return x.earlier(ctx, p, targeted)
	}
	if p.last == 0 || p.dead <= p.last {
		return obj, fmt.Errorf("ordinary inode or unstable version: %w", f.ErrCorrupt)
	}
	obj = f.Object{Key: f.Key{Volume: d.id, Object: strconv.FormatUint(uint64(in.num), 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Snapshot: fmt.Sprintf("fc-%08x-%d", x.stream.Sequence, p.dead)}, Status: f.Historical, Size: in.size}
	obj.Links = []f.Link{f.Named(f.Link{Parent: "2", Visibility: f.Deleted, Reason: "last name removed in sealed fast commit, historical only"}, p.deleted)}
	obj.Evidence = []f.Finding{{Check: "ext4 fast commit", Result: "sealed", Reason: fmt.Sprintf("sequence %d, %d sealed groups, create %d, inode %d, last unlink %d, %d of %d inode bytes, stale tail %t", x.stream.Sequence, len(x.stream.Groups), p.first, p.last, p.dead, len(in.bytes), d.inodeSize, x.stream.Stale)}}
	switch {
	case in.flags&inlineFlag != 0:
		if len(p.edits) != 0 {
			return f.Object{}, f.ErrCorrupt
		}
		if in.size <= 60 {
			if in.size > 0 {
				obj.Runs = []f.Run{{Span: f.Span{Length: in.size}, Member: d.member.ID, State: f.Data, Physical: in.loc + 40, Reason: "sealed fast-commit inline bytes"}}
			}
		} else {
			runs, e := d.mapping(ctx, in)
			if e != nil {
				return f.Object{}, e
			}
			obj.Runs = runs
		}
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "inline source", Result: "sealed", Reason: "payload inside the checksum-covered inode record"})
	case in.flags&extentFlag != 0:
		runs, e := x.createdExtent(ctx, p)
		if e != nil {
			return f.Object{}, e
		}
		obj.Runs = runs
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "extent content", Result: "unverified", Reason: "fast commit protects the mapping only, data blocks can be overwritten independently"})
	default:
		return f.Object{}, f.ErrCorrupt
	}
	return obj, nil
}

// A new extent must be present in both the sealed ADD_RANGE and the
// corresponding inode. No evidence about allocation is inferred from EOF.
func (x *fastScan) createdExtent(ctx context.Context, p *fastFile) ([]f.Run, error) {
	d, in := x.s.d, p.latest
	area := in.bytes[40:100]
	if u16(area, 0) != 0xf30a || u16(area, 4) != 4 || u16(area, 6) != 0 || int(u16(area, 2)) != len(p.edits) || len(p.edits) < 1 || len(p.edits) > 4 {
		return nil, f.ErrCorrupt
	}
	seen := map[int64]bool{}
	for i, r := range p.edits {
		if r.Kind != fast.Add || !bytes.Equal(r.Value[4:], area[12+i*12:24+i*12]) {
			return nil, f.ErrCorrupt
		}
		b := int64(u32(r.Value, 12)) | int64(u16(r.Value, 10))<<32
		n := int64(u16(r.Value, 8))
		if b < 1 || n == 0 || n > 32768 || b > d.blocks-n {
			return nil, f.ErrCorrupt
		}
		x.blocksChecked += n
		if x.blocksChecked > 1<<23 {
			return nil, f.ErrBudget
		}
		for j := b; j < b+n; j++ {
			if seen[j] {
				return nil, f.ErrCorrupt
			}
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if e := x.newBlock(ctx, j); e != nil {
				return nil, e
			}
			seen[j] = true
		}
	}
	in.deleted = true
	return d.mapping(ctx, in)
}

type fastClaim struct {
	start, end int64
	owner      *fastFile
}

func fastPhysical(r fast.Record) (int64, int64) {
	n := int64(u16(r.Value, 8))
	if n > 32768 {
		n -= 32768
	}
	return int64(u32(r.Value, 12)) | int64(u16(r.Value, 10))<<32, n
}

// A later seal can allocate a released block without changing the
// ordinary bitmap. Include live files and other inode generations.
func (x *fastScan) ownership() {
	slices.SortFunc(x.claims, func(a, b fastClaim) int {
		if a.start < b.start {
			return -1
		}
		if a.start > b.start {
			return 1
		}
		return 0
	})
	var prior fastClaim
	for _, c := range x.claims {
		if c.start < prior.end && c.owner != prior.owner {
			c.owner.conflict = true
			prior.owner.conflict = true
		}
		if c.end > prior.end {
			prior = c
		}
	}
}
