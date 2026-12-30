package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The feature affects how a name can be granted. Do not infer it from
// one resealed primary sector. Check the matching allocation group
// headers at the declared stride and do not vote away a valid conflict.
func (g geometry) parentCopies(ctx context.Context, m f.Member, main []byte) (string, error) {
	d := disk{geometry: g, m: m}
	stride := g.block * g.agblocks
	want := groupLayout(main)
	confirmed := 0
	for i := int64(1); i < g.ags; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if g.agSize(i)*g.block < 3*g.sector {
			continue
		}
		b, ok, err := f.Exact(ctx, m.View, i*stride, g.sector)
		if err != nil {
			return "", err
		}
		if !ok || string(b[:4]) != "XFSB" || !checked(b, 224) {
			continue
		}
		if !bytes.Equal(groupLayout(b), want) || u32(b, 220) != 0 || b[126] > 1 ||
			u16(b, 176) != 0 || u64(b, 56) != g.root && u64(b, 56) != math.MaxUint64 {
			return "conflicting XFS parent pointer layout", nil
		}
		valid := true
		for _, space := range []bool{true, false} {
			if _, e := d.header(ctx, i, space); e != nil {
				if !isolated(e) {
					return "", e
				}
				valid = false
				break
			}
		}
		if valid {
			confirmed++
		}
	}
	if confirmed < 2 {
		return "XFS parent pointers need two matching secondary groups", nil
	}
	return "", nil
}

type parentKey struct {
	number uint64
	name   string
}
type parentEdge struct {
	parentKey
	gen     uint32
	trusted bool
}

func edgeFor(r entry, in inode, verified bool) parentEdge {
	return parentEdge{parentKey{in.number, r.name}, in.gen, verified}
}

// One byte-exact component in a single parent cannot point to two
// generations. The same name in two different directories is legal.
type parentSet map[parentKey]uint32

func (set parentSet) add(name, value []byte) error {
	if len(value) != 12 || len(name) == 0 || len(name) > 255 || bytes.IndexByte(name, 0) >= 0 || bytes.IndexByte(name, '/') >= 0 || string(name) == "." || string(name) == ".." {
		return f.ErrCorrupt
	}
	k := parentKey{u64(value, 0), string(name)}
	if _, dup := set[k]; dup || k.number == 0 || k.number == math.MaxUint64 {
		return f.ErrCorrupt
	}
	set[k] = u32(value, 8)
	return nil
}
func (set parentSet) matches(edge parentEdge) bool {
	g, ok := set[edge.parentKey]
	return ok && edge.trusted && g == edge.gen
}

func (d *disk) readParents(ctx context.Context, in inode) (parentSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !d.parents || in.attr == nil || !d.streamHome(in.number) {
		return nil, f.ErrGap
	}
	if in.attr.format == extents || in.attr.format == btree {
		set := parentSet{}
		if _, e := d.leafAttributes(ctx, in, set, false); e != nil {
			return nil, e
		}
		return set, nil
	}
	attrs, e := d.shortAttributes(*in.attr)
	if e != nil {
		return nil, e
	}
	set := parentSet{}
	for _, a := range attrs {
		if a.flags == 8 {
			if err := set.add(a.name, a.value); err != nil {
				return nil, err
			}
		}
	}
	return set, nil
}

func (d *disk) checkParentDir(ctx context.Context, in inode, edge parentEdge) (bool, error) {
	if in.number == d.root {
		return d.streamHome(in.number), nil
	}
	if !edge.trusted {
		return false, nil
	}
	set, e := d.readParents(ctx, in)
	if e != nil && !isolated(e) {
		return false, e
	}
	return e == nil && len(set) == 1 && set.matches(edge), nil
}

// A forward path cannot authorize recovery on its own. A reverse
// pointer by itself cannot create an output path or a new link either.
func (s *scanner) confirmParentLinks(ctx context.Context, in inode, o *f.Object) error {
	set, e := s.d.readParents(ctx, in)
	if e != nil && !isolated(e) {
		return e
	}
	s.applyParentLinks(in, o, set, e == nil)
	return nil
}

func (s *scanner) applyParentLinks(in inode, o *f.Object, set parentSet, valid bool) {
	edges := s.parentEdges[in.number]
	ok := valid && len(edges) == len(o.Links) && uint64(len(set)) == uint64(in.links) && len(edges) <= len(set)
	hits := 0
	for i := range o.Links {
		l := &o.Links[i]
		if ok && l.Proven && l.Visibility == f.Visible && set.matches(edges[i]) && l.Parent == strconv.FormatUint(edges[i].number, 10) {
			hits++
			l.Reason = fmt.Sprintf("XFS parent pointer matches name bytes, parent %d generation %d and verified ancestors", edges[i].number, edges[i].gen)
		} else {
			l.Proven = false
			l.Reason = "XFS parent pointer or ancestor unconfirmed, forward name only"
		}
	}
	result := "corroborated"
	if hits == 0 || hits != len(o.Links) || uint64(hits) != uint64(in.links) {
		result = "incomplete"
	}
	o.Evidence = append(o.Evidence, f.Finding{Check: "XFS parent pointers", Result: result,
		Reason: fmt.Sprintf("%d of %d forward paths confirmed, %d inode links, current namespace only", hits, len(o.Links), in.links)})
}
