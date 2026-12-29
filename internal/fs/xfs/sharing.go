package xfs

import (
	"context"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// A reference counts a mapping, not a distinct inode. The same file
// can use a shared block at two or more logical positions.
type shareMismatch struct {
	region
	files, staged, refs int64
}
type shareEdge struct{ at, files, staged, refs int64 }

// Compare two fully validated trees before clipping to a caller's
// question. A missing tree cannot be interpreted as an empty one.
func (g *ag) compareRefs(ctx context.Context, rows []reverseExtent) error {
	if g.pendingRefs == nil {
		return nil
	}
	refs := *g.pendingRefs
	g.pendingRefs = nil
	g.mismatches = nil
	if e := ctx.Err(); e != nil {
		return e
	}
	if len(rows) > 1<<18 || len(refs) > 1<<18 {
		return f.ErrBudget
	}
	edges := make([]shareEdge, 0, 2*(len(rows)+len(refs)))
	for i, r := range rows {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		switch {
		case r.data():
			edges = append(edges, shareEdge{at: r.first, files: 1}, shareEdge{at: r.end, files: -1})
		case r.owner == stagingOwner:
			edges = append(edges, shareEdge{at: r.first, staged: 1}, shareEdge{at: r.end, staged: -1})
		}
	}
	for i, r := range refs {
		if i%512 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		edges = append(edges, shareEdge{at: r.first, refs: int64(r.refs)}, shareEdge{at: r.end, refs: -int64(r.refs)})
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].at < edges[j].at })
	var out []shareMismatch
	var at, files, staged, count int64
	for i, e := range edges {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if e.at != at {
			// Normal count records exist for two or more references.
			// A count of one is a reservation for a CoW operation.
			agree := staged == 0 && (count == 0 && files <= 1 || count >= 2 && files == count) ||
				staged == 1 && files == 0 && count == 1
			if !agree {
				n := len(out)
				if n > 0 && out[n-1].end == at && out[n-1].files == files && out[n-1].refs == count && out[n-1].staged == staged {
					out[n-1].end = e.at
				} else {
					if n >= 1<<18 {
						return f.ErrBudget
					}
					out = append(out, shareMismatch{region{at, e.at}, files, staged, count})
				}
			}
			at = e.at
		}
		files += e.files
		staged += e.staged
		count += e.refs
	}
	if files != 0 || staged != 0 || count != 0 {
		return f.ErrCorrupt
	}
	g.mismatches = out
	return ctx.Err()
}

func (g *ag) agreement(at, end int64) (int64, bool) {
	j := sort.Search(len(g.mismatches), func(i int) bool { return g.mismatches[i].end > at })
	if j == len(g.mismatches) {
		return end, true
	}
	x := g.mismatches[j]
	if x.first > at {
		return min(end, x.first), true
	}
	return min(end, x.end), false
}

func (d *disk) reportMismatches(ctx context.Context, id int64, q u.Query, emit func(u.Observation) error) error {
	for _, p := range d.groups[id].mismatches {
		if e := ctx.Err(); e != nil {
			return e
		}
		start := (id*d.agblocks + p.first) * d.block
		if start >= q.End() {
			break
		}
		w, ok := q.Clip(f.Span{Offset: start, Length: (p.end - p.first) * d.block})
		if !ok {
			continue
		}
		// Both sources can agree that an extent is occupied but differ
		// on its sharing. Preserve their original observations verbatim.
		why := fmt.Sprintf("XFS AG %d sharing mismatch, reverse records %d, CoW claims %d, count tree value %d", id, p.files, p.staged, p.refs)
		if e := emit(u.Observation{Span: w, Source: why, Kind: u.Unknown}); e != nil {
			return e
		}
	}
	return nil
}
