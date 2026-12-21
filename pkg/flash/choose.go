package flash

import (
	"cmp"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Key identifies one logical unit in one authenticated media generation.
type Key struct {
	Image, Volume string
	Logical       uint64
}
type State uint8

const (
	Absent State = iota
	Present
	Revoked
	Unavailable
	Conflict
	FailedMove
)

// Candidate must already have a validated header and normalized sequence.
// FailedMove is reserved for a format-certified interrupted relocation.
// Never use it for ordinary corruption, unreadable input or an unknown tag.
type Candidate struct {
	Key      Key
	Physical int64
	Order    uint64
	Source   string
	State    State
}
type Choice struct {
	State    State
	Winner   Candidate
	Observed []Candidate
	Reverted bool
}

// Choose selects a verified physical owner. Only an explicitly failed
// relocation may be skipped. A newer unreadable update, a deletion or
// conflicting top rank prevents fallback. Decisions retain all evidence.
func Choose(ctx context.Context, key Key, in []Candidate) (Choice, error) {
	if ctx == nil || key.Image == "" || key.Volume == "" || !f.ValidText(key.Image, 256) || !f.ValidText(key.Volume, 256) {
		return Choice{}, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return Choice{}, e
	}
	if len(in) > 1<<16 {
		return Choice{}, f.ErrBudget
	}
	seen := make(map[int64]bool, len(in))
	for _, c := range in {
		if e := ctx.Err(); e != nil {
			return Choice{}, e
		}
		if c.Physical < 0 || c.Source == "" || !f.ValidText(c.Source, 512) || c.State < Present || c.State > FailedMove || c.State == Conflict {
			return Choice{}, f.ErrRange
		}
		if c.Key != key || seen[c.Physical] {
			return Choice{}, f.ErrCorrupt
		}
		seen[c.Physical] = true
	}
	out := Choice{Observed: slices.Clone(in)}
	slices.SortFunc(out.Observed, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(b.Order, a.Order), cmp.Compare(a.Physical, b.Physical))
	})
	for i, c := range out.Observed {
		if e := ctx.Err(); e != nil {
			return Choice{}, e
		}
		if i+1 < len(in) && out.Observed[i+1].Order == c.Order {
			out.State = Conflict
			return out, nil
		}
		if c.State == FailedMove {
			out.State = Unavailable
			continue
		}
		out.State = c.State
		if c.State == Present {
			out.Winner = c
			out.Reverted = i > 0
		}
		break
	}
	return out, ctx.Err()
}
