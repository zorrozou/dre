package hfsplus

import (
	"context"
	"fmt"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

type catalogName struct {
	parent uint32
	raw    string
	folder bool
}
type entry struct {
	catalogName
	id, created uint32
	row         []byte
}
type catalog struct {
	nodes          map[uint32]entry
	back           map[uint32]catalogName
	order          []uint32
	files, folders uint32
}

func (c *catalog) row(key string, b []byte) error {
	if len(key) < 6 || len(key) > 516 || int(u16([]byte(key), 4))*2+6 != len(key) || len(b) < 2 {
		return f.ErrCorrupt
	}
	parent := u32([]byte(key), 0)
	raw := key[6:]
	kind := u16(b, 0)
	switch kind {
	case 1, 2:
		if len(raw) == 0 || kind == 1 && len(b) != 88 || kind == 2 && len(b) != 248 {
			return f.ErrCorrupt
		}
		id := u32(b, 8)
		if id != 2 && id < 16 || id == 2 && (kind != 1 || parent != 1) || id != 2 && parent < 2 {
			return f.ErrCorrupt
		}
		if _, exists := c.nodes[id]; exists {
			return f.ErrCorrupt
		}
		c.nodes[id] = entry{catalogName{parent, raw, kind == 1}, id, u32(b, 12), b}
		if kind == 2 {
			c.files++
			c.order = append(c.order, id)
		} else if id != 2 {
			c.folders++
		}
	case 3, 4:
		if len(raw) != 0 || len(b) < 10 || u16(b, 8) > 255 {
			return f.ErrCorrupt
		}
		end := 10 + 2*int(u16(b, 8))
		if end > len(b) || end == 10 {
			return f.ErrCorrupt
		}
		if _, exists := c.back[parent]; exists {
			return f.ErrCorrupt
		}
		c.back[parent] = catalogName{u32(b, 4), string(b[10:end]), kind == 3}
	default:
		return f.ErrCorrupt
	}
	return nil
}

// Follow only exact raw names. HFS+ thread records identify the parent
// and name independently of the catalog index. A missing thread cannot
// authorize delivery by directory, even if the name happens to be valid.
func (c *catalog) path(x entry) (names.Path, bool, bool) {
	var chain []string
	ok := true
	guard := f.NewWalkGuard(128)
	for {
		if guard.Visit(uint64(x.id)) != nil {
			return names.Path{}, false, false
		}
		if c.back[x.id] != x.catalogName {
			ok = false
		}
		if x.id == 2 {
			break
		}
		if x.parent == 2 && x.folder {
			s, _ := names.Decode(x.raw, names.UTF16BE)
			if strings.HasPrefix(s, "\x00\x00\x00\x00HFS+ Private Data") || strings.HasPrefix(s, ".HFS+ Private Directory Data") {
				return names.Path{}, false, true
			}
		}
		chain = append(chain, x.raw)
		p, present := c.nodes[x.parent]
		if !present || !p.folder {
			return names.Path{}, false, false
		}
		x = p
	}
	var path names.Path
	for i := len(chain) - 1; i >= 0; i-- {
		next, valid := path.Append(chain[i], names.UTF16BE)
		if !valid {
			return names.Path{}, false, false
		}
		path = next
	}
	return path, ok, false
}

type item struct {
	entry entry
	fork  fork
}
type scanner struct {
	d        *disk
	cat      catalog
	pending  []item
	issues   []f.Finding
	conflict map[forkID]bool
}

func (s *scanner) note(id uint32, reason string) {
	if len(s.issues) < 48 {
		s.issues = append(s.issues, f.Finding{Check: "HFS+ catalog", Result: "unavailable", Reason: "CNID " + number(id) + " " + reason})
	}
}

func (d *disk) catalog(ctx context.Context) (f.Scanner, error) {
	s := &scanner{d: d, cat: catalog{nodes: map[uint32]entry{}, back: map[uint32]catalogName{}}}
	c := &s.cat
	if e := d.walk(ctx, d.cat, true, c.row); e != nil {
		return nil, e
	}
	if !c.nodes[2].folder || c.files != u32(d.header, 32) || c.folders != u32(d.header, 36) {
		return nil, f.ErrCorrupt
	}
	for _, id := range c.order {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		x := c.nodes[id]
		b := x.row
		mode := u16(b, 42) & 0xf000
		// A symlink, device, private hard-link file or compressed resource
		// must not silently turn into ordinary empty file data.
		regular := (mode == 0 || mode == 0x8000) && b[41]&0x20 == 0 && u16(b, 2)&0x3c00 == 0
		switch string(b[48:52]) {
		case "hlnk", "slnk", "fdrp":
			regular = false
		}
		for i, offset := range []int{88, 168} {
			key := forkID{file: id, resource: i == 1}
			xfork, e := d.assemble(ctx, key, x.created, b[offset:offset+80])
			if e != nil {
				if !damage(e) {
					return nil, e
				}
				s.note(id, "invalid fork extent record")
				continue
			}
			if e = d.reserve(xfork); e != nil {
				return nil, e
			}
			if !regular || i == 1 && xfork.size == 0 {
				continue
			}
			if len(s.pending) >= 1<<18 {
				return nil, f.ErrBudget
			}
			s.pending = append(s.pending, item{entry: x, fork: xfork})
		}
	}
	bad, e := d.conflicts(ctx)
	if e != nil {
		return nil, e
	}
	s.conflict = bad
	return s, nil
}

func (d *disk) checked(ctx context.Context, x fork) ([]f.Run, error) {
	var out []f.Run
	for _, r := range trim(x.runs, x.size) {
		if r.State == f.Missing {
			out = append(out, r)
			continue
		}
		for at := int64(0); at < r.Length; at += d.block {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			pos := r.Physical + at
			used, e := d.allocation.At(ctx, uint64(pos/d.block))
			if e != nil && !damage(e) {
				return nil, e
			}
			part := f.Run{Span: f.Span{Offset: r.Offset + at, Length: min(d.block, r.Length-at)}, State: f.Data, Member: r.Member, Physical: pos}
			if e != nil || used != 1 {
				part.State = f.Missing
				part.Reason = "HFS+ allocation bit clear or unavailable"
				part.Member = ""
				part.Physical = 0
			}
			if n := len(out); n > 0 {
				prev := &out[n-1]
				if prev.End() == part.Offset && prev.State == part.State && prev.Reason == part.Reason && (part.State == f.Missing || prev.Physical+prev.Length == part.Physical) {
					prev.Length += part.Length
					continue
				}
			}
			out = append(out, part)
			if len(out) > 32768 {
				return nil, f.ErrBudget
			}
		}
	}
	if len(out) > 32768 {
		return nil, f.ErrBudget
	}
	return out, nil
}

func (s *scanner) object(ctx context.Context, x item) (f.Object, error) {
	var none f.Object
	file := x.fork
	if s.conflict[file.id] {
		return none, f.ErrCorrupt
	}
	path, proven, private := s.cat.path(x.entry)
	if private {
		return none, f.ErrCorrupt
	}
	var links []f.Link
	if path.String() != "" {
		state, reason := f.Visible, "catalog keys and thread records match through the root, exact names only"
		if !proven {
			state, reason = f.Unknown, "missing or inconsistent catalog thread"
		}
		links = []f.Link{f.Named(f.Link{Visibility: state, Path: path.String(), Proven: proven, Parent: number(x.entry.parent), Reason: reason}, path)}
	}
	runs, e := s.d.checked(ctx, file)
	if e != nil {
		return none, e
	}
	which := "data"
	if file.id.resource {
		which = "resource"
	}
	proof := []f.Finding{
		{Check: "HFS+ catalog", Result: "linked", Reason: "root index and leaf chain agree, no independent content checksum"},
		{Check: "HFS+ fork", Result: which, Reason: fmt.Sprintf("%d overflow records, allocation checked per block", len(s.d.extra[file.id]))},
	}
	return f.Object{Key: file.key, Size: file.size, Status: f.Live, Runs: runs, Links: links, Evidence: proof}, nil
}

func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var out f.Batch
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if limit < 1 || cursor > uint64(len(s.pending)) {
		return out, f.ErrRange
	}
	if cursor == 0 {
		out.Issues = append(out.Issues, s.issues...)
	}
	i := int(cursor)
	runs := 0
	for i < len(s.pending) && i-int(cursor) < min(limit, 64) && runs < 4096 {
		if e := ctx.Err(); e != nil {
			return f.Batch{}, e
		}
		x := s.pending[i]
		i++
		o, e := s.object(ctx, x)
		if e != nil {
			if !damage(e) {
				return f.Batch{}, e
			}
			out.Issues = append(out.Issues, f.Finding{Check: "HFS+ fork", Result: "unavailable", Reason: "private or conflicting allocation for CNID " + number(x.entry.id)})
			continue
		}
		out.Objects = append(out.Objects, o)
		runs += len(o.Runs)
	}
	out.Next = uint64(i)
	out.Done = i == len(s.pending)
	return out, nil
}
