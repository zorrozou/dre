package xfs

import (
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A block image is usable only with the exact commit's full index
// and all referenced entries. Never fill holes from the live directory.
// An empty, decoded directory is distinct from an unavailable version.
func (s *scanner) pastEntries(ctx context.Context, old inode, parent uint64) ([]entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := s.d
	if old.format == local {
		rows, p, err := d.short(old)
		if err != nil || p != parent {
			return nil, nil
		}
		return rows, nil
	}
	if old.mode != directory || old.realtime || old.format != extents || old.count != 1 || old.size != d.dirBlock ||
		old.links == 0 || old.gen == 0 || old.birth == 0 || old.lsn>>32 != 1 || old.lsn >= d.logHead ||
		d.v4 || d.external || d.secondary || !d.cleanEndpoint || d.activeTail != 0 || len(d.dirPages) == 0 {
		return nil, nil
	}
	if _, ok := aliasCommit(s.hist[old.number], old.lsn); !ok {
		return nil, nil
	}
	rows, e := d.blockNames(ctx, old, parent)
	if e != nil {
		if !isolated(e) {
			return nil, e
		}
		return nil, nil
	}
	if rows == nil {
		rows = []entry{}
	}
	return rows, nil
}

// Classification only refines a name already accepted as a historical
// hint. Decode the immediately newer image of the same directory once.
// No change is inferred across an unreadable or ambiguous image.
func (s *scanner) followingNames(old, after inode, rows []entry) map[string]entry {
	d := s.d
	if d.v4 || d.external || d.secondary || !d.cleanEndpoint || d.activeTail != 0 ||
		old.lsn == 0 || old.lsn >= after.lsn || after.lsn >= d.logHead || old.lsn>>32 != 1 ||
		after.lsn>>32 != 1 || old.number == 0 || old.number != after.number ||
		old.gen == 0 || old.gen != after.gen || old.birth == 0 || old.birth != after.birth ||
		old.mode != directory || old.links == 0 || after.mode != directory || after.links == 0 ||
		rows == nil {
		return nil
	}
	// Do not choose between two conflicting images of one directory
	// within the same commit.
	seq := s.hist[old.number]
	if _, ok := aliasCommit(seq, old.lsn); !ok {
		return nil
	}
	if _, ok := aliasCommit(seq, after.lsn); !ok {
		return nil
	}
	next := make(map[string]entry, len(rows))
	for _, r := range rows {
		if r.number == 0 || r.name == "" {
			return nil
		}
		if _, ok := next[r.name]; ok {
			return nil
		}
		next[r.name] = r
	}
	return next
}

// Histories are kept in descending commit order. A missing or duplicated
// item for this exact commit cannot establish a change to the file.
func aliasCommit(h []inode, stamp uint64) (inode, bool) {
	i := sort.Search(len(h), func(i int) bool { return h[i].lsn <= stamp })
	if i == len(h) || h[i].lsn != stamp || i+1 < len(h) && h[i+1].lsn == stamp {
		return inode{}, false
	}
	return h[i], true
}

func (s *scanner) endedAlias(r entry, next map[string]entry, observed, changed uint64) f.NameChange {
	var none f.NameChange
	if next == nil || observed == 0 || observed >= changed || r.number == 0 || r.kind != 0 && r.kind != 1 {
		return none
	}
	if !s.linkedBeforeRetirement(r, observed, changed) {
		return none
	}
	h := s.hist[r.number]
	event, ok := aliasCommit(h, changed)
	if !ok {
		return none
	}
	result := f.NameChange{Timeline: "xlog", Observed: observed, Changed: changed}
	if replacement, present := next[r.name]; present {
		if replacement.number == r.number || replacement.number == 0 || replacement.kind != 0 && replacement.kind != 1 {
			return none
		}
		target, ok := aliasCommit(s.hist[replacement.number], changed)
		if !ok || target.number != replacement.number || target.mode != regular || target.links == 0 || target.birth == 0 || target.gen == 0 {
			return none
		}
		result.Kind = f.NameReassigned
	} else if event.links > 0 {
		result.Kind = f.AliasRemoved
	} else {
		result.Kind = f.LastUnlink
	}
	return result
}

// Require a linked child of this generation at the observation, followed
// by the same incarnation through retirement on or after lower.
func (s *scanner) linkedBeforeRetirement(r entry, observed, lower uint64) bool {
	h := s.hist[r.number]
	if len(h) < 2 || h[0].number != r.number || h[0].mode != 0 || h[0].links != 0 ||
		h[0].lsn < lower || h[0].lsn >= s.d.logHead || h[0].birth == 0 || h[0].gen == 0 {
		return false
	}
	retired := h[0]
	same := func(v inode) bool {
		return v.number == r.number && v.birth == retired.birth && v.gen != 0 && v.gen+1 == retired.gen && v.mode == regular
	}
	j := sort.Search(len(h), func(i int) bool { return h[i].lsn <= observed })
	if j == 0 || j > 256 || j == len(h) || h[j].lsn == 0 || h[j].links == 0 || !same(h[j]) || j+1 < len(h) && h[j+1].lsn == h[j].lsn {
		return false
	}
	// Check the same incarnation through retirement. In reverse order
	// zero-link states can only precede the still-linked ones.
	linked := false
	for i := 1; i <= j; i++ {
		if !same(h[i]) || h[i].lsn >= h[i-1].lsn || linked && h[i].links == 0 {
			return false
		}
		linked = linked || h[i].links != 0
	}

	return true
}
