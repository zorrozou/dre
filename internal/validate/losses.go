package validate

import (
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Losses computes usable lengths from ordered, coalesced gaps, avoiding
// a content re-read for every overlapping format match.
type Losses struct {
	gaps   []c.Span
	prefix []int64
}

func IndexLosses(w c.Span, gaps []c.Span) (Losses, error) {
	if !w.Valid() {
		return Losses{}, c.ErrRange
	}
	if len(gaps) > 32768 {
		return Losses{}, c.ErrBudget
	}
	table := Losses{gaps: gaps, prefix: make([]int64, len(gaps)+1)}
	end := int64(-1)
	for i, g := range gaps {
		if !w.Contains(g) || g.Offset <= end {
			return Losses{}, c.ErrCorrupt
		}
		end = g.End()
		table.prefix[i+1] = table.prefix[i] + g.Length
	}
	return table, nil
}

func (t Losses) before(at int64) int64 {
	j := sort.Search(len(t.gaps), func(i int) bool { return t.gaps[i].End() > at })
	n := t.prefix[j]
	if j < len(t.gaps) && t.gaps[j].Offset < at {
		n += at - t.gaps[j].Offset
	}
	return n
}

func (t Losses) Readable(r c.Span) int64 {
	return r.Length - (t.before(r.End()) - t.before(r.Offset))
}
