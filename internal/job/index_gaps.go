package job

import (
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Compare only declared gaps in the same coordinate system. These are
// normalized during planning. A different, malformed or incomplete layout
// gets the regular full check. Never open any member to form this hint.
type indexGaps struct {
	read    c.Span
	gaps    []c.Span
	members []c.MemberSpec
	carving bool
}

func canonicalGaps(read c.Span, gaps []c.Span) bool {
	if !read.Valid() || len(gaps) > 4096 {
		return false
	}
	for i, s := range gaps {
		if !read.Contains(s) || i > 0 && gaps[i-1].End() >= s.Offset {
			return false
		}
	}
	return true
}

func declaredGaps(q c.Request, carving bool) indexGaps {
	if !canonicalGaps(q.Read, q.Gaps) {
		return indexGaps{}
	}
	out := indexGaps{read: q.Read, gaps: q.Gaps, carving: carving}
	if q.Storage == nil {
		if q.Source == "" || q.Device {
			return indexGaps{}
		}
		return out
	}
	members := q.Storage.Members
	if q.Source != "" || q.Device || len(members) == 0 || len(members) > 256 {
		return indexGaps{}
	}
	n, readable := 0, false
	for i, m := range members {
		if m.Device || m.ID == "" || i > 0 && members[i-1].ID >= m.ID {
			return indexGaps{}
		}
		if m.MissingBytes != 0 {
			if m.MissingBytes < 0 || m.Path != "" || m.Read != (c.Span{}) || len(m.Gaps) > 0 {
				return indexGaps{}
			}
			continue
		}
		n += len(m.Gaps)
		if m.Path == "" || n > 4096 || !canonicalGaps(m.Read, m.Gaps) {
			return indexGaps{}
		}
		readable = true
	}
	if !readable {
		return indexGaps{}
	}
	out.members = members
	return out
}

func (a indexGaps) conflicts(b indexGaps) bool {
	if !a.read.Valid() || a.read != b.read || a.carving != b.carving || len(a.members) != len(b.members) {
		return false
	}
	different := !slices.Equal(a.gaps, b.gaps)
	for i, x := range a.members {
		y := b.members[i]
		if x.ID != y.ID || x.Read != y.Read || x.MissingBytes != y.MissingBytes {
			return false
		}
		if !slices.Equal(x.Gaps, y.Gaps) {
			different = true
		}
	}
	return different
}
