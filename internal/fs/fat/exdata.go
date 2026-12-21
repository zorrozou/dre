package fat

import (
	"context"
	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (s *scanner) linear(ctx context.Context, n *file) error {
	count := uint64((n.size-1)/s.grid.Unit + 1)
	if _, err := s.grid.Range(n.first, count); err != nil {
		s.note(n.at, "contiguous exFAT allocation exceeds cluster heap")
		n.skipped = true
		return nil
	}
	for i := uint64(0); i < count; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.claim(n, n.first+i); err != nil {
			return err
		}
	}
	n.stop = c.Stop{Status: c.End, At: n.first + count - 1, Visited: len(n.ids)}
	return nil
}
func (s *scanner) deletedEx(ctx context.Context, n *file) ([]c.Segment, error) {
	var parts []c.Segment
	count := uint64((n.size-1)/s.grid.Unit + 1)
	if count > maxClusters {
		return nil, f.ErrBudget
	}
	if n.contiguous {
		// NoFatChain provides positions independently. Never follow a stale
		// FAT entry even if it happens to describe a plausible allocation.
		if _, err := s.grid.Range(n.first, count); err != nil {
			return nil, nil
		}
		for i := uint64(0); i < count; i++ {
			id := n.first + i
			ok, err := s.exAvailable(ctx, id, true)
			if err != nil {
				return nil, err
			}
			if _, used := s.owners[id]; used || !ok {
				parts = segment(parts, id, f.Missing, "exFAT range claimed or allocation unknown")
			} else {
				parts = segment(parts, id, f.Data, "retained contiguous exFAT layout, currently free")
			}
		}
		return parts, nil
	}
	// A reused node cannot authorize any successor. Check before lookup.
	read := func(ctx context.Context, id uint64) (c.Link, error) {
		ok, err := s.exAvailable(ctx, id, true)
		if err != nil {
			return c.Link{}, err
		}
		if _, used := s.owners[id]; used || !ok {
			return c.Link{Status: c.Conflict}, nil
		}
		return s.lookup(ctx, id)
	}
	stop, err := s.grid.Walk(ctx, n.first, int(count), read, func(step c.Step) error {
		switch step.Link.Status {
		case c.Next, c.End, c.Free:
			parts = segment(parts, step.ID, f.Data, "retained exFAT chain position, currently free")
		default:
			parts = segment(parts, step.ID, f.Missing, "unconfirmed deleted exFAT allocation")
		}
		return nil
	})
	if err == f.ErrBudget || stop.Status == c.Cycle || stop.Status == c.Outside {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parts, nil
}
