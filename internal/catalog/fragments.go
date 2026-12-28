package catalog

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Collapsing is one-way. Only a later, ownerless fragment may lose
// permission to publish an overlapping block. Named objects, versions,
// streams and snapshots always remain distinct.
type fragmentKey struct {
	volume, member, storage string
	delta                   int64
}
type FragmentCoverage struct {
	hardOnly  bool
	protected *FragmentCoverage
	indexed   int
	ranges    map[fragmentKey][]c.Span
	count     int
}

func (a *FragmentCoverage) insert(k fragmentKey, w c.Span) error {
	if a.count >= 1<<18 {
		return c.ErrBudget
	}
	a.count++
	values := a.ranges[k]
	i := sort.Search(len(values), func(i int) bool { return values[i].End() >= w.Offset })
	j := i
	end := w.End()
	for j < len(values) && values[j].Offset <= end {
		w.Offset = min(w.Offset, values[j].Offset)
		end = max(end, values[j].End())
		j++
	}
	w.Length = end - w.Offset
	a.ranges[k] = slices.Replace(values, i, j, w)
	return nil
}

// Use the driver's byte address, version and logical-to-member displacement,
// not a data digest. Round a proven final short block up so an unbound leaf
// cannot re-export the same data plus the unnamed block tail.
func (a *FragmentCoverage) index(ctx context.Context, driver string, unit int64, earlier []c.Candidate) error {
	if a.ranges == nil {
		a.ranges = make(map[fragmentKey][]c.Span)
	}
	for a.indexed < len(earlier) {
		x := &earlier[a.indexed]
		a.indexed++
		if x.Driver != driver || x.File == nil {
			continue
		}
		old := x.File
		retain := a.hardOnly && repeatable(old)
		base := int64(0)
		if old.Fragment != nil {
			base = old.Fragment.Offset
		}
		for _, r := range old.Runs {
			if e := ctx.Err(); e != nil {
				return e
			}
			if r.State != f.Data || !r.Valid() || r.End() > math.MaxInt64-base {
				continue
			}
			w := f.Span{Offset: r.Physical, Length: r.Length}
			if !w.Valid() {
				return c.ErrCorrupt
			}
			if unit > 0 && unit <= 1<<20 && w.Offset%unit == 0 && r.End() == old.Size && (base+r.Offset)%unit == 0 && w.Length%unit != 0 {
				pad := unit - w.Length%unit
				if w.End() <= math.MaxInt64-pad {
					w.Length += pad
				}
			}
			k := fragmentKey{old.Key.Volume, r.Member, old.Key.StorageVersion, w.Offset - (base + r.Offset)}
			if retain {
				// Only the independently mapped span can repeat. Keep excluding
				// the unknown tail beyond the earlier file's recorded end.
				if w.Length == r.Length {
					continue
				}
				w.Offset += r.Length
				w.Length -= r.Length
			}
			if e := a.insert(k, w); e != nil {
				return e
			}
		}
	}
	return nil
}

// Restrict operates on a private copy of an incoming batch, before grading.
// Rebuilding the same coverage from persisted candidates makes resume
// independent of any volatile scanner state.
func (a *FragmentCoverage) Restrict(ctx context.Context, driver string, probe c.Probe, earlier []c.Candidate, o *c.Object) (int64, bool, error) {
	if o.Fragment == nil {
		return 0, false, nil
	}
	if e := validateObject(*o, probe); e != nil {
		return 0, false, e
	}
	if e := a.index(ctx, driver, probe.BlockSize, earlier); e != nil {
		return 0, false, e
	}
	var out []f.Run
	var excluded, kept int64
	for _, r := range o.Runs {
		if e := ctx.Err(); e != nil {
			return 0, false, e
		}
		if r.State != f.Data {
			out = append(out, r)
			continue
		}
		k := fragmentKey{o.Key.Volume, r.Member, o.Key.StorageVersion, r.Physical - (o.Fragment.Offset + r.Offset)}
		windows := a.ranges[k]
		pos, end := r.Physical, r.Physical+r.Length
		i := sort.Search(len(windows), func(i int) bool { return windows[i].End() > pos })
		appendRange := func(stop int64, covered bool) {
			if stop <= pos {
				return
			}
			run := f.Run{Span: f.Span{Offset: r.Offset + (pos - r.Physical), Length: stop - pos}, State: f.Data, Physical: pos, Member: r.Member, Reason: r.Reason}
			if covered {
				excluded += run.Length
				run.State, run.Physical, run.Member, run.Reason = f.Missing, 0, "", "already identified by earlier source and logical mapping"
			} else {
				kept += run.Length
			}
			out = append(out, run)
			pos = stop
		}
		for ; i < len(windows) && windows[i].Offset < end; i++ {
			if len(out) >= 32768 {
				return 0, false, c.ErrBudget
			}
			appendRange(windows[i].Offset, false)
			appendRange(min(end, windows[i].End()), true)
		}
		appendRange(end, false)
	}
	if len(out) > 32768 {
		return 0, false, c.ErrBudget
	}
	if excluded > 0 && kept > 0 {
		o.Runs = out
		o.Evidence = append(o.Evidence, f.Finding{Check: "fragment overlap", Result: "restricted", Reason: fmt.Sprintf("%d bytes already covered by earlier mappings or their final allocation units", excluded)})
	}
	return excluded, excluded > 0 && kept == 0, nil
}
