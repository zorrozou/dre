package ext4

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/zorrozou/dre/pkg/btree"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// These pages are observations from an explicitly requested historical
// layout. The active filesystem's allocator cannot supply their identity.
type rawNode struct {
	id, first   int64
	level       int
	fingerprint [32]byte
	children    []rawReference
	leaf        []leafExtent
}

type rawReference struct {
	id, first int64
	level     int
}

type rawLayout struct {
	block, blocks          int64
	nodes                  map[int64]*rawNode
	roots                  []int64
	missing, tail, markers int64
	decoded                int
}

const (
	maxObservedNodes = 65536
	maxObservedKeys  = 1 << 20
	maxRawRuns       = 32768
)

func (l *rawLayout) collect(page f.PageCandidate) error {
	if page.Number <= 0 || page.Number >= l.blocks || page.Length != l.block || int64(len(page.Bytes)) != l.block {
		return nil
	}
	b := page.Bytes
	n := int(u16(b, 2))
	level := int(u16(b, 6))
	capacity := (len(b) - 12) / 12
	declared := int(u16(b, 4))
	if u16(b, 0) != 0xf30a || n == 0 || n > declared || declared > capacity || level > 5 {
		return nil
	}
	if len(l.nodes) >= maxObservedNodes || n > maxObservedKeys-l.decoded {
		return f.ErrBudget
	}
	item := &rawNode{id: page.Number, first: int64(u32(b, 12)), level: level}
	if level == 0 {
		items, err := readLeaf(b, page.Number, l.blocks, false)
		if err != nil || len(items) == 0 {
			return nil
		}
		item.leaf = items
	} else {
		prev := int64(-1)
		for i := 0; i < n; i++ {
			at := 12 + 12*i
			start := int64(u32(b, at))
			id := int64(u32(b, at+4)) | int64(u16(b, at+8))<<32
			if start <= prev || id <= 0 || id >= l.blocks || id == item.id {
				return nil
			}
			item.children = append(item.children, rawReference{id, start, level - 1})
			prev = start
		}
	}
	item.fingerprint = sha256.Sum256(b)
	if l.nodes[item.id] != nil {
		return f.ErrCorrupt
	}
	l.nodes[item.id] = item
	if item.first == 0 {
		l.roots = append(l.roots, item.id)
	}
	l.decoded += n
	return nil
}

func collectLayouts(ctx context.Context, m f.Member, sizes []int64) ([]*rawLayout, error) {
	if m.View == nil || m.Size <= 0 {
		return nil, f.ErrRange
	}
	layouts := map[int64]*rawLayout{}
	for _, b := range sizes {
		if b < 1024 || b > 65536 || b&(b-1) != 0 || layouts[b] != nil {
			return nil, f.ErrRange
		}
		layouts[b] = &rawLayout{block: b, blocks: m.Size / b, nodes: make(map[int64]*rawNode)}
	}
	plan := f.PagePlan{Sizes: sizes, Marker: []byte{10, 243}, MaxHits: 1 << 20}
	nodes, keys := 0, 0
	stats, e := f.WalkPages(ctx, m.View, f.Span{Length: m.Size}, plan, func(page f.PageCandidate) error {
		l := layouts[page.Length]
		count, decoded := len(l.nodes), l.decoded
		if e := l.collect(page); e != nil {
			return e
		}
		nodes += len(l.nodes) - count
		keys += l.decoded - decoded
		if nodes > maxObservedNodes || keys > maxObservedKeys {
			return f.ErrBudget
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	var result []*rawLayout
	for _, s := range stats {
		l := layouts[s.Size]
		l.missing, l.tail, l.markers = s.Missing, s.Trailing, s.Hits
		result = append(result, l)
	}
	return result, nil
}

type rawMapping struct {
	assumed     []f.Span
	chain       bool
	previousEnd int64
	pages       []*rawNode
	extents     []leafExtent
}

// A detached index is usable only as a complete tree, with exact lower
// bounds at every level. No claimed child may be missing. A failed walk
// must discard everything it has emitted, including a usable-looking prefix.
func (l *rawLayout) tree(ctx context.Context, id int64, budget *int) (rawMapping, error) {
	root := l.nodes[id]
	if root == nil || root.first != 0 {
		return rawMapping{}, f.ErrCorrupt
	}
	var out rawMapping
	type page = btree.Page[int64, rawReference, leafExtent]
	t := btree.Tree[int64, rawReference, leafExtent]{
		Root: rawReference{id, 0, root.level}, Compare: cmp.Compare[int64],
		ID:     func(ref rawReference) uint64 { return uint64(ref.id) },
		Limits: btree.Limits{Depth: 6, Pages: maxObservedNodes, Keys: maxObservedKeys},
		Read: func(ctx context.Context, ref rawReference) (page, error) {
			node := l.nodes[ref.id]
			if node == nil || node.level != ref.level || node.first != ref.first {
				return page{}, btree.ErrInvalid
			}
			cost := 1 + len(node.children) + len(node.leaf)
			if cost > *budget {
				return page{}, f.ErrBudget
			}
			*budget -= cost
			out.pages = append(out.pages, node)
			p := page{Values: node.leaf, Children: node.children}
			for _, c := range node.children {
				p.Keys = append(p.Keys, c.first)
			}
			for _, entry := range node.leaf {
				p.Keys = append(p.Keys, entry.logical)
			}
			return p, nil
		},
	}
	e := t.Walk(ctx, btree.Range[int64]{End: 1 << 32}, func(leaf btree.Leaf[int64, rawReference, leafExtent]) error {
		if len(leaf.Values) == 0 {
			return btree.ErrInvalid
		}
		last := leaf.Values[len(leaf.Values)-1]
		if last.logical+last.count > leaf.End {
			return btree.ErrInvalid
		}
		out.extents = append(out.extents, leaf.Values...)
		return nil
	})
	if errors.Is(e, btree.ErrLimit) {
		e = f.ErrBudget
	}
	if errors.Is(e, btree.ErrInvalid) {
		e = f.ErrCorrupt
	}
	if e != nil {
		return rawMapping{}, e
	}
	if e = out.checkPhysical(ctx); e != nil {
		return rawMapping{}, e
	}
	return out, nil
}

func (m rawMapping) checkPhysical(ctx context.Context) error {
	if len(m.extents) == 0 || m.extents[0].logical != 0 {
		return f.ErrCorrupt
	}
	// Include both data and metadata pages in one disjointness check.
	claims := make([]f.Span, 0, len(m.pages)+len(m.extents))
	for _, page := range m.pages {
		claims = append(claims, f.Span{Offset: page.id, Length: 1})
	}
	end := int64(0)
	for _, x := range m.extents {
		if x.logical < end || x.count < 1 || x.physical < 1 {
			return f.ErrCorrupt
		}
		end = x.logical + x.count
		claims = append(claims, f.Span{Offset: x.physical, Length: x.count})
	}
	slices.SortFunc(claims, func(a, b f.Span) int { return cmp.Compare(a.Offset, b.Offset) })
	for i := 1; i < len(claims); i++ {
		if claims[i-1].End() > claims[i].Offset {
			return f.ErrCorrupt
		}
	}
	return ctx.Err()
}

// Never extend a prefix past the last extent. Index fences prove holes
// between entries only after every descendant has passed structural checks.
func (m rawMapping) runs(block int64, member string, limit int64) ([]f.Run, error) {
	var out []f.Run
	appendRange := func(r f.Run) error {
		if !r.Valid() {
			return f.ErrCorrupt
		}
		if len(out) > 0 {
			last := &out[len(out)-1]
			if last.End() == r.Offset && last.State == r.State && last.Reason == r.Reason && (r.State == f.Zero || last.Physical+last.Length == r.Physical) {
				last.Length += r.Length
				return nil
			}
		}
		if len(out) >= maxRawRuns {
			return f.ErrBudget
		}
		out = append(out, r)
		return nil
	}
	at := int64(0)
	gap := 0
	for _, x := range m.extents {
		start := x.logical * block
		if start < at {
			return nil, f.ErrCorrupt
		}
		if start > at {
			hole := f.Run{Span: f.Span{Offset: at, Length: min(start, limit) - at}, State: f.Zero, Reason: "hole inside complete prior extent tree"}
			if gap < len(m.assumed) && m.assumed[gap].Offset < start {
				if m.assumed[gap].Offset != at || m.assumed[gap].End() != start {
					return nil, f.ErrCorrupt
				}
				hole.State = f.AssumedZero
				hole.Reason = "zero hypothesis between detached mapping pages"
				gap++
			}
			if e := appendRange(hole); e != nil {
				return nil, e
			}
		}
		if start >= limit {
			break
		}
		n := min(x.count*block, limit-start)
		r := f.Run{Span: f.Span{Offset: start, Length: n}}
		if x.unwritten {
			r.State = f.Zero
			r.Reason = "unwritten prior extent"
		} else {
			r.State = f.Data
			r.Member = member
			r.Physical = x.physical * block
		}
		if e := appendRange(r); e != nil {
			return nil, e
		}
		at = r.End()
		if at >= limit {
			break
		}
	}
	if len(out) == 0 || gap < len(m.assumed) && m.assumed[gap].Offset < limit {
		return nil, f.ErrCorrupt
	}
	return out, nil
}
