package romfs

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

type entry struct {
	record
	parent int64
	path   names.Path
}

// The root is its own "." record. Children instead start with a hard link
// to the directory (which already has a record in its parent). Follow only
// directory and sibling edges during enumeration, never symlink contents.
func (d disk) walk(ctx context.Context) ([]entry, map[int64]record, error) {
	nodes := make(map[int64]record)
	guard := f.NewWalkGuard(maxEntries)
	todo := []entry{{record: record{at: d.root, target: d.root}, parent: d.root}}
	claims := []u.Claim{{Member: d.member.ID, Span: f.Span{Length: d.root}}}
	var files []entry
	left := 32 << 20
	for i := 0; i < len(todo); i++ {
		dir := todo[i]
		dot, up := false, false
		namesInDir := make(map[string]bool)
		for at := dir.target; at != 0; {
			if e := ctx.Err(); e != nil {
				return nil, nil, e
			}
			if e := guard.Visit(uint64(at)); e != nil {
				return nil, nil, e
			}
			r, e := d.read(ctx, at)
			if e != nil {
				return nil, nil, e
			}
			if namesInDir[r.name] {
				return nil, nil, f.ErrCorrupt
			}
			namesInDir[r.name] = true
			nodes[at] = r
			claims = append(claims, u.Claim{Member: d.member.ID, Span: f.Span{Offset: at, Length: r.end - at}})
			at = r.next
			switch r.name {
			case ".":
				if i == 0 && (r.at != d.root || r.kind != directory) || i != 0 && r.kind != link || r.target != dir.at {
					return nil, nil, f.ErrCorrupt
				}
				dot = true
				continue
			case "..":
				if r.kind != link || r.target != dir.parent {
					return nil, nil, f.ErrCorrupt
				}
				up = true
				continue
			}
			p, ok := dir.path.Child(r.name)
			if !ok {
				return nil, nil, f.ErrCorrupt
			}
			left -= p.Cost()
			if left < 0 {
				return nil, nil, f.ErrBudget
			}
			x := entry{record: r, parent: dir.at, path: p}
			switch r.kind {
			case directory:
				todo = append(todo, x)
			case link, regular:
				files = append(files, x)
			}
		}
		if !dot || !up {
			return nil, nil, f.ErrCorrupt
		}
	}
	hits, e := u.FindOverlaps(ctx, []f.Slot{{ID: d.member.ID, Size: d.size, Role: d.member.Role}}, claims)
	if e != nil {
		return nil, nil, e
	}
	if len(hits) != 0 {
		return nil, nil, f.ErrCorrupt
	}
	return files, nodes, nil
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

// A hard link can only name a record already proven reachable in this
// inventory. Do not parse a plausible second header inside a file body.
// Cache final targets so a long shared suffix never causes quadratic work.
func target(ctx context.Context, r record, nodes map[int64]record, resolved map[int64]int64) (record, error) {
	if r.kind != link {
		return r, nil
	}
	var seen []int64
	for r.kind == link {
		if e := ctx.Err(); e != nil {
			return record{}, e
		}
		if at, ok := resolved[r.at]; ok {
			if at == 0 {
				return record{}, f.ErrCorrupt
			}
			r = nodes[at]
			break
		}
		seen = append(seen, r.at)
		resolved[r.at] = 0
		next, ok := nodes[r.target]
		if !ok || next.name == "." || next.name == ".." {
			return record{}, f.ErrCorrupt
		}
		r = next
	}
	if r.kind == directory {
		return record{}, f.ErrCorrupt
	}
	for _, at := range seen {
		resolved[at] = r.at
	}
	return r, nil
}

func (d disk) scan(ctx context.Context) ([]f.Object, error) {
	files, nodes, e := d.walk(ctx)
	if e != nil {
		return nil, e
	}
	indices := make(map[int64]int)
	resolved := make(map[int64]int64)
	var out []f.Object
	for _, x := range files {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		r, e := target(ctx, x.record, nodes, resolved)
		if e != nil {
			return nil, e
		}
		if r.kind != regular {
			continue
		}
		i, ok := indices[r.at]
		if !ok {
			i = len(out)
			indices[r.at] = i
			o := f.Object{Key: f.Key{Volume: d.id, Object: id(r.at)}, Status: f.Live, Size: r.size,
				Evidence: []f.Finding{
					{Check: "ROMFS metadata", Result: "matched", Reason: fmt.Sprintf("prefix and padded file header checksums, record %d, unique allocation at %d, no independent payload checksum", r.at, r.data)},
				}}
			if r.size > 0 {
				o.Runs = []f.Run{{State: f.Data, Member: d.member.ID, Physical: r.data, Span: f.Span{Length: r.size}}}
			}
			out = append(out, o)
		}
		if len(out[i].Links) >= 1024 {
			return nil, f.ErrBudget
		}
		name := f.Named(f.Link{Parent: id(x.parent), Visibility: f.Visible, Proven: true, Reason: fmt.Sprintf("checked ROMFS sibling chain, name at %d, target record %d", x.at, r.at)}, x.path)
		out[i].Links = append(out[i].Links, name)
	}
	return out, nil
}
