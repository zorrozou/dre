package xfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const maxFileRuns = 32768

// logicalRuns keeps the original run boundaries unless a regular file
// would exceed the object limit. Only adjacent logical zeroes supported
// by XFS extent metadata can be collapsed. Neither holes in the medium
// nor physical zero bytes are evidence of logical zeroes.
type logicalRuns struct {
	runs    []f.Run
	compact bool
	zero    f.Run
	sparse  int64
}

func (x *logicalRuns) add(ctx context.Context, r f.Run, allow bool) error {
	if !x.compact {
		if len(x.runs) < maxFileRuns {
			x.runs = append(x.runs, r)
			return nil
		}
		if !allow {
			return f.ErrBudget
		}
		x.compact = true
		old := x.runs
		x.runs = old[:0]
		// Folding never grows the prefix, so the unread suffix is unchanged.
		for i, v := range old {
			if i%1024 == 0 {
				if e := ctx.Err(); e != nil {
					return e
				}
			}
			if e := x.fold(v); e != nil {
				return e
			}
		}
		clear(old[len(x.runs):])
	}
	return x.fold(r)
}

func (x *logicalRuns) fold(r f.Run) error {
	eligible := r.State == f.Zero && r.Unit == nil && r.Physical == 0 && r.Member == "" && (r.Reason == "sparse range" || r.Reason == "unwritten extent")
	if x.zero.Length > 0 && (!eligible || r.Offset != x.zero.End()) {
		x.flush()
	}
	if len(x.runs) >= maxFileRuns {
		return f.ErrBudget
	}
	if !eligible {
		x.runs = append(x.runs, r)
		return nil
	}
	if x.zero.Length == 0 {
		x.zero = r
	} else {
		x.zero.Length += r.Length
	}
	if r.Reason == "sparse range" {
		x.sparse += r.Length
	}
	return nil
}

func (x *logicalRuns) flush() {
	if x.zero.Length == 0 {
		return
	}
	if x.sparse > 0 && x.sparse < x.zero.Length {
		x.zero.Reason = fmt.Sprintf("logical zeroes from %d sparse bytes, %d unwritten bytes", x.sparse, x.zero.Length-x.sparse)
	}
	x.runs = append(x.runs, x.zero)
	x.zero = f.Run{}
	x.sparse = 0
}

func (x *logicalRuns) finish() []f.Run {
	x.flush()
	return x.runs
}
