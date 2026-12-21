package fat

import (
	"context"
	"fmt"
	"strconv"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func segment(parts []c.Segment, id uint64, state f.State, reason string) []c.Segment {
	physical := state == f.Data || state == f.Inferred
	if !physical {
		id = 0
	}
	if n := len(parts); n > 0 {
		p := &parts[n-1]
		if p.State == state && p.Reason == reason && (!physical || p.First+p.Count == id) {
			p.Count++
			return parts
		}
	}
	return append(parts, c.Segment{First: id, Count: 1, State: state, Reason: reason})
}
func (s *scanner) liveMapping(ctx context.Context, n *file) ([]c.Segment, error) {
	var parts []c.Segment
	for i, id := range n.ids {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if s.ex != nil {
			ok, e := s.exAvailable(ctx, id, false)
			if e != nil {
				return nil, e
			}
			if !ok {
				parts = segment(parts, id, f.Missing, "unconfirmed exFAT allocation")
				continue
			}
		}
		switch {
		case s.owners[id] != n:
			parts = segment(parts, id, f.Missing, "cluster claimed by multiple active objects")
		case i == len(n.ids)-1 && n.stop.Status != c.End:
			parts = segment(parts, id, f.Missing, "unverified FAT allocation at chain stop")
		default:
			parts = segment(parts, id, f.Data, "")
		}
	}
	return parts, nil
}

// Classic FAT deletion may erase the whole linked list. The short entry
// still identifies a starting cluster. Adjacency is a hypothesis only.
func (s *scanner) deletedMapping(ctx context.Context, n *file) ([]c.Segment, error) {
	var parts []c.Segment
	count := uint64((n.size-1)/s.grid.Unit + 1)
	for i := uint64(0); i < min(count, 8192); i++ {
		id := n.first + i
		if _, err := s.grid.Range(id, 1); err != nil {
			break
		}
		if _, claimed := s.owners[id]; claimed {
			parts = segment(parts, id, f.Missing, "active object claims cluster")
			break
		}
		v, err := s.lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		if v.Status != c.Free {
			parts = segment(parts, id, f.Missing, fmt.Sprintf("cluster not confirmed free: %s", v.Status))
			break
		}
		if i == 0 {
			parts = segment(parts, id, f.Data, "first cluster retained by deleted entry, now free")
		} else {
			parts = segment(parts, id, f.Inferred, "chain cleared, adjacency alone is insufficient")
		}
	}
	return parts, nil
}
func (s *scanner) object(ctx context.Context, n *file) (f.Object, error) {
	links, valid := n.paths()
	o := f.Object{Key: f.Key{Volume: s.id, Object: strconv.FormatInt(n.at, 10)}, Status: f.Live, Size: n.size, Links: links}
	o.Evidence = []f.Finding{{Check: "directory entry", Result: "parsed", Reason: fmt.Sprintf("byte %d, first cluster %d, %s", n.at, n.first, n.rawName)}}
	if n.deleted {
		o.Status = f.Deleted
		o.Evidence = append(o.Evidence, f.Finding{Check: "historical ownership", Result: "unknown", Reason: "current free space cannot prove absence of intervening writes"})
	}
	if !valid || n.skipped {
		o.Unresolved = "untrusted parent or inconsistent file allocation"
		if n.size > 0 {
			o.Runs = []f.Run{{Span: f.Span{Length: n.size}, State: f.Missing, Reason: o.Unresolved}}
		}
		return o, nil
	}
	if n.size == 0 {
		return o, nil
	}
	var parts []c.Segment
	var err error
	if n.deleted {
		if s.ex != nil {
			parts, err = s.deletedEx(ctx, n)
		} else {
			parts, err = s.deletedMapping(ctx, n)
		}
	} else {
		parts, err = s.liveMapping(ctx, n)
		o.Evidence = append(o.Evidence, f.Finding{Check: "allocation chain", Result: string(n.stop.Status), Reason: fmt.Sprintf("visited %d clusters, stopped at %d", len(n.ids), n.stop.At)})
	}
	if err != nil {
		return f.Object{}, err
	}
	o.Runs, err = s.grid.Map(s.member.ID, n.size, n.initialized, parts)
	return o, err
}
