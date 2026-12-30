package xfs

import (
	"context"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// The same deleted name can occur in an earlier short or block directory
// and again after conversion to leaf1. Keep the match separate from the
// presentation-only hints. It never supplies an extent or authorizes a path.
type leafOrigin struct {
	parent, compact, expanded uint64
	raw                       string
	path                      names.Path
}

func (o leafOrigin) matches(link f.Link) bool {
	return o.parent != 0 && o.compact != 0 && o.expanded > o.compact && o.raw != "" && o.path.String() != "" &&
		link.Parent == strconv.FormatUint(o.parent, 10) && link.Path == o.path.String() && link.Original == o.path.Original() &&
		!link.Proven && link.Visibility == f.Deleted && link.Change == (f.NameChange{})
}

// Examine adjacent versions of this same parent. Every old name must
// still refer to the same number on the first logged data page. The child
// itself must be unique in both views, and linked at the old observation.
func (s *scanner) leafOrigins(ctx context.Context, in inode, prefix names.Path, h []inode, images []leafImage) (map[string]uint64, error) {
	n := len(images)
	if s.growthStopped || n == 0 || n >= len(h) || n >= 16 {
		return nil, nil
	}
	first := images[n-1]
	prior := h[n]
	if first.first == nil || first.stamp != h[n-1].lsn || prior.lsn == 0 || prior.lsn >= first.stamp || prior.number != in.number ||
		prior.birth != in.birth || prior.gen != in.gen || prior.mode != directory || prior.links != in.links || prior.realtime {
		return nil, nil
	}
	_, old, err := s.retirementImage(ctx, in.number, prior.lsn)
	if err != nil {
		return nil, err
	}
	if len(old) == 0 || len(old) >= len(first.first) {
		return nil, nil
	}
	counts := make(map[uint64]int, len(first.first))
	for _, id := range first.first {
		counts[id]++
	}
	for name, id := range old {
		if first.first[name] != id {
			return nil, nil
		}
	}
	for name, id := range old {
		if counts[id] != 1 || !s.linkedBeforeRetirement(entry{number: id, kind: 1, name: name}, prior.lsn, first.stamp) {
			continue
		}
		path, ok := prefix.Child(name)
		if !ok {
			continue
		}
		if s.grown == nil {
			s.grown = map[uint64]leafOrigin{}
		}
		if _, dup := s.grown[id]; dup {
			s.grown[id] = leafOrigin{}
		} else {
			s.growthCost += path.Cost() + len(name) + 192
			if s.growthCost > 8<<20 {
				s.grown = nil
				s.growthStopped = true
				s.note(0, "historical directory growth budget reached")
				return nil, nil
			}
			s.grown[id] = leafOrigin{in.number, prior.lsn, first.stamp, name, path}
		}
	}
	return old, ctx.Err()
}

// A single, unclassified compact link duplicated by the checked layout
// transition does not contradict the later three-image leaf proof.
// File identity, every mapping and the free-space change are still
// checked independently by aliasUnlink.
func (s *scanner) leafOriginFor(id uint64, h []inode, w leafRetirement) (leafOrigin, bool) {
	o := s.grown[id]
	links := s.links[id]
	if len(links) != 1 || !o.matches(links[0]) || len(h) < 4 || h[len(h)-1].number != id || h[len(h)-1].lsn != o.compact ||
		h[len(h)-1].links != 1 || o.expanded > w.before {
		return leafOrigin{}, false
	}
	if !w.twoLinks && (w.parent != o.parent || w.initial != o.raw) {
		return leafOrigin{}, false
	}
	return o, true
}
