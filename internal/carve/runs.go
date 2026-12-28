package carve

import (
	"context"
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
)

// Run is parallel to Headers for block drivers only. End is exclusive.
// Neither raw bytes nor user-supplied strings are checkpointed here.
type Run struct {
	End  int64  `json:"end"`
	Kind string `json:"kind"`
}

func (g Group) run(start int64) (c.Span, string, error) {
	i, ok := slices.BinarySearch(g.Headers, start)
	if !ok || len(g.Runs) != len(g.Headers) || len(g.Footers) > 0 {
		return c.Span{}, "", c.ErrCorrupt
	}
	r := g.Runs[i]
	if r.End <= start || r.Kind == "" || i > 0 && g.Runs[i-1].End > start || i+1 < len(g.Headers) && r.End > g.Headers[i+1] {
		return c.Span{}, "", c.ErrCorrupt
	}
	return c.Span{Offset: start, Length: r.End - start}, r.Kind, nil
}

// CheckRuns validates persisted bounds even when some candidates have
// already passed the validation checkpoint.
func (m Markers) CheckRuns(ds []driver.Driver, q c.Request, cursor int64) error {
	if len(m.Groups) == 0 {
		return nil
	}
	if len(ds) != len(m.Groups) {
		return c.ErrCorrupt
	}
	for i, g := range m.Groups {
		d := ds[i]
		if g.Name != d.Name {
			return c.ErrCorrupt
		}
		if d.Blocks == nil {
			if len(g.Runs) != 0 {
				return c.ErrCorrupt
			}
			continue
		}
		grid, err := d.Blocks(q)
		if err != nil {
			return err
		}
		if len(g.Runs) != len(g.Headers) || len(g.Footers) > 0 {
			return c.ErrCorrupt
		}
		for _, start := range g.Headers {
			w, kind, e := g.run(start)
			if e != nil || grid.Known == nil || !grid.Known(kind) || w.End() > cursor || !grid.ValidRun(q.Read, w, q.MaxRecord) {
				return c.ErrCorrupt
			}
		}
	}
	return nil
}

func blocks(ctx context.Context, rule validate.Grid, bound, w c.Span, g *Group, prev Group, remaining *int) (*validate.Blocks, error) {
	if !rule.Aligned(bound, w) || rule.Known == nil || rule.Classify == nil || rule.Check == nil {
		return nil, c.ErrRange
	}
	return rule.Reader(w, func(part c.Span, b []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind := rule.Classify(b)
		if kind == "" {
			return nil
		}
		joins := func(x *Group) bool {
			if len(x.Runs) == 0 || (part.Offset-bound.Offset)%rule.Limit == 0 {
				return false
			}
			r := x.Runs[len(x.Runs)-1]
			return r.End == part.Offset && r.Kind == kind
		}
		if joins(g) {
			g.Runs[len(g.Runs)-1].End = part.End()
			return nil
		}
		if len(g.Runs) == 0 && part.Offset == w.Offset && joins(&prev) {
			g.join = true
		} else {
			if *remaining <= 0 {
				return fmt.Errorf("%w: marker count", c.ErrBudget)
			}
			*remaining--
		}
		g.Headers = append(g.Headers, part.Offset)
		g.Runs = append(g.Runs, Run{End: part.End(), Kind: kind})
		return nil
	}), nil
}

func (dst *Group) appendGroup(g Group) error {
	if g.join {
		n := len(dst.Runs)
		if n == 0 || len(g.Runs) == 0 || len(g.Runs) != len(g.Headers) || n != len(dst.Headers) ||
			g.Headers[0] != dst.Runs[n-1].End || g.Runs[0].Kind != dst.Runs[n-1].Kind {
			return c.ErrCorrupt
		}
		dst.Runs[n-1].End = g.Runs[0].End
		g.Headers, g.Runs = g.Headers[1:], g.Runs[1:]
	}
	dst.Headers = append(dst.Headers, g.Headers...)
	dst.Footers = append(dst.Footers, g.Footers...)
	dst.Runs = append(dst.Runs, g.Runs...)
	return nil
}
