package ext4

import (
	"context"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Convert a validated leaf into byte intervals in one prior volume.
// Only intervals between entries of the same leaf are known holes here.
func (node *rawNode) chainPage(block int64) f.ChainPage {
	p := f.ChainPage{ID: uint64(node.id), Metadata: f.Span{Offset: node.id * block, Length: block}}
	next := node.first
	for _, x := range node.leaf {
		if x.logical > next {
			p.Extents = append(p.Extents, f.ChainExtent{Span: f.Span{Offset: next * block, Length: (x.logical - next) * block}, Kind: f.ChainHole})
		}
		kind := f.ChainData
		if x.unwritten {
			kind = f.ChainUnwritten
		}
		p.Extents = append(p.Extents, f.ChainExtent{Span: f.Span{Offset: x.logical * block, Length: x.count * block}, Physical: x.physical * block, Kind: kind})
		next = x.logical + x.count
	}
	return p
}

func (l *rawLayout) merged(c f.Chain) (rawMapping, error) {
	out := rawMapping{chain: true}
	for _, id := range c.Pages {
		p := l.nodes[int64(id)]
		if p == nil || len(p.leaf) == 0 {
			return rawMapping{}, f.ErrCorrupt
		}
		out.pages = append(out.pages, p)
	}
	if len(out.pages) > 1 {
		previous := out.pages[len(out.pages)-2]
		last := previous.leaf[len(previous.leaf)-1]
		out.previousEnd = (last.logical + last.count) * l.block
	}
	for _, x := range c.Extents {
		if !x.Valid() || x.Offset%l.block != 0 || x.Length%l.block != 0 || x.Physical%l.block != 0 {
			return rawMapping{}, f.ErrCorrupt
		}
		switch x.Kind {
		case f.ChainAssumedZero:
			out.assumed = append(out.assumed, x.Span)
		case f.ChainHole:
			continue
		case f.ChainData, f.ChainUnwritten:
			out.extents = append(out.extents, leafExtent{logical: x.Offset / l.block, physical: x.Physical / l.block, count: x.Length / l.block, unwritten: x.Kind == f.ChainUnwritten})
		default:
			return rawMapping{}, f.ErrCorrupt
		}
	}
	if len(out.extents) == 0 || len(out.pages) == 0 {
		return rawMapping{}, f.ErrCorrupt
	}
	return out, nil
}

func (s *rawSearch) scanLeaves(ctx context.Context) error {
	var pages []f.ChainPage
	for _, node := range s.layout.nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(node.leaf) > 0 {
			pages = append(pages, node.chainPage(s.layout.block))
		}
	}
	s.anchors = make(map[int64]map[int]bool)
	limits := s.options.Chain
	if limits == (f.ChainLimits{}) {
		limits = f.ChainLimits{MaxDepth: 64, MaxStates: 65536, MaxWork: 64 << 20}
	}
	stats, e := f.WalkChains(ctx, pages, limits, func(c f.Chain) (bool, error) {
		cost := len(c.Pages) + len(c.Extents)
		if cost > s.keys {
			return false, f.ErrBudget
		}
		s.keys -= cost
		if len(c.Pages) == 1 {
			// No extension can change the bytes at zero.
			x := c.Extents[0]
			if x.Kind != f.ChainData {
				return false, nil
			}
			b, ok, err := f.Exact(ctx, s.member.View, x.Physical, 4)
			if err != nil {
				return false, err
			}
			if !ok {
				s.unavailable++
				return false, nil
			}
			if !s.starts(b) {
				return false, nil
			}
		}
		m, err := s.layout.merged(c)
		if err != nil {
			return false, err
		}
		found, err := s.evaluate(ctx, m)
		if err != nil {
			return false, err
		}
		// A checked first gzip member is self-delimiting. Appending another
		// leaf cannot change its mapping and would repeat the inflation.
		if found && s.format == priorGZIP {
			return false, nil
		}
		// Inspect later compatible endings as well. An earlier endpoint is
		// not evidence that the remainder cannot contain a second footer.
		return c.Extents[len(c.Extents)-1].End() <= s.options.MaxRecord, nil
	})
	if e != nil {
		return e
	}
	// Iterating maps directly here would change evidence order on resume.
	ordered := make([]int64, 0, len(s.anchors))
	for anchor := range s.anchors {
		ordered = append(ordered, anchor)
	}
	slices.Sort(ordered)
	for _, anchor := range ordered {
		targets := s.anchors[anchor]
		for idx := range targets {
			obj := &s.objects[idx]
			if len(obj.Evidence) >= 256 {
				return f.ErrBudget
			}
			reason := fmt.Sprintf("anchor %d, %d accepted mappings at this anchor, %d prefixes checked in this search, %d conflicting extensions, %d work units", anchor, len(targets), stats.States, stats.Rejected, stats.Work)
			result := "structural"
			if len(targets) > 1 {
				result = "multiple"
			}
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior leaf chains", Result: result, Reason: reason})
			s.saved += len(reason) + 80
			if s.saved > 16<<20 {
				return f.ErrBudget
			}
		}
	}
	return nil
}
