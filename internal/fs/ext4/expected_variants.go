package ext4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ver "github.com/zorrozou/dre/pkg/history"
)

// Every choice covers a whole logical block (clipped at EOF). Equal
// alternatives do not contribute to the combinatorial search.
type extentChoice struct {
	base      f.Run
	log       []f.Run
	different int
	later     bool
}

type extentSearch struct {
	vol                 f.Volume
	want                f.ExpectedFile
	choices             []extentChoice
	differences, logged int
	attempts, passes    int
	extra               int64
	limited             bool
}

const maxAlternativeBlocks = 8
const maxAlternativeBytes = 1 << 30

// Source data is consumed through a historical object view, including
// the storage layer's gap rules. No bytes are stored in a plan or report.
func (x *extentSearch) try(ctx context.Context, obj *f.Object, runs []f.Run, source string, extra bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if extra {
		if obj.Size > maxAlternativeBytes-x.extra {
			x.limited = true
			return false, nil
		}
		x.extra += obj.Size
	}
	tmp := *obj
	tmp.Runs = runs
	tmp.Unresolved = ""
	v, e := x.vol.MapObject("expected-extent", tmp)
	if e != nil {
		return false, e
	}
	h := sha256.New()
	var at int64
	x.passes++
	e = v.Read(ctx, f.Span{Length: tmp.Size}, func(p f.Piece) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Offset != at || p.Length <= 0 || int64(len(p.Bytes)) != p.Length || p.State != f.Data && p.State != f.Zero && !content.Reconstructed(p.Extent) && !content.Decoded(p.Extent) {
			return f.ErrGap
		}
		h.Write(p.Bytes)
		at = p.End()
		return nil
	})
	if errors.Is(e, f.ErrGap) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if at != tmp.Size {
		return false, f.ErrCorrupt
	}
	x.attempts++
	if hex.EncodeToString(h.Sum(nil)) != x.want.SHA256 {
		return false, nil
	}
	obj.Runs = runs
	obj.Unresolved = ""
	obj.Evidence = append(obj.Evidence, x.finding("matched", source))
	return true, nil
}
func (x *extentSearch) finding(result, source string) f.Finding {
	return f.Finding{Check: "expected extent", Result: result, Reason: fmt.Sprintf("%s, %d complete digests in %d passes, %d log blocks considered, %d different, %d extra logical bytes, variant limit reached %t", source, x.attempts, x.passes, x.logged, x.differences, x.extra, x.limited)}
}

func (x *extentSearch) add(c extentChoice) error {
	if len(x.choices) >= 32768 {
		return f.ErrBudget
	}
	if c.log == nil && len(x.choices) != 0 {
		p := &x.choices[len(x.choices)-1]
		if p.log == nil && p.base.End() == c.base.Offset && p.base.State == c.base.State && p.base.Reason == c.base.Reason && p.base.Member == c.base.Member && (p.base.State == f.Zero || p.base.Physical+p.base.Length == c.base.Physical) {
			p.base.Length += c.base.Length
			return nil
		}
	}
	x.choices = append(x.choices, c)
	return nil
}

func (x *extentSearch) layout(use func(extentChoice) bool) []f.Run {
	runs := make([]f.Run, 0, len(x.choices))
	for _, c := range x.choices {
		if c.log != nil && use(c) {
			runs = append(runs, c.log...)
		} else {
			runs = append(runs, c.base)
		}
	}
	return runs
}
func (x *extentSearch) search(ctx context.Context, obj *f.Object) error {
	if x.logged != 0 && x.differences != 0 {
		history := x.layout(func(extentChoice) bool { return true })
		if ok, e := x.try(ctx, obj, history, "prefer verified pre-deletion journal", false); e != nil || ok {
			return e
		}
		later := 0
		var subset uint64
		for _, c := range x.choices {
			if c.different > 0 && c.later {
				later++
				if c.different <= maxAlternativeBlocks {
					subset |= 1 << (c.different - 1)
				}
			}
		}
		if later > 0 && later < x.differences {
			runs := x.layout(func(c extentChoice) bool { return c.later })
			if ok, e := x.try(ctx, obj, runs, "replace post-deletion writes", true); e != nil || ok {
				return e
			}
		}
		if x.differences > maxAlternativeBlocks {
			x.limited = true
		} else {
			last := (uint64(1) << x.differences) - 1
			for mask := uint64(1); mask < last && !x.limited; mask++ {
				if mask == subset {
					continue
				}
				runs := x.layout(func(c extentChoice) bool { return c.different > 0 && mask&(1<<(c.different-1)) != 0 })
				if ok, e := x.try(ctx, obj, runs, fmt.Sprintf("mixed block selection mask %x", mask), true); e != nil || ok {
					return e
				}
			}
		}
	}
	obj.Unresolved = "no complete mapping matched the expected file digest"
	obj.Evidence = append(obj.Evidence, x.finding("unavailable", "no trusted complete match"))
	return nil
}

// A validated JBD2 escape means the first four bytes were replaced by
// zeros on disk. Preserve physical provenance by reading the fixed magic
// from the checked transaction header. The rest is the actual data tag.
func (s *formerFiles) logRuns(r pageRecord, logical f.Span, physical int64) ([]f.Run, error) {
	if r.Order < 1 || r.Order > uint64(len(s.h.index.Transactions)) || len(s.h.mapping) == 0 {
		return nil, f.ErrCorrupt
	}
	tx := s.h.index.Transactions[uint64(len(s.h.index.Transactions))-r.Order]
	reason := fmt.Sprintf("pre-deletion transaction %d start %d commit %d tag data %d for block %d", tx.Sequence, tx.Start, tx.Commit, r.Value.LogBlock, r.Value.Target)
	member := s.h.mapping[0].Member
	row := f.Run{Span: logical, State: f.Data, Member: member, Physical: physical, Reason: reason}
	if !r.Value.Escaped {
		return []f.Run{row}, nil
	}
	start := int64(tx.Start) * s.d.block
	for _, m := range s.h.mapping {
		if m.Contains(f.Span{Offset: start, Length: 4}) {
			head := row
			head.Physical = m.Physical + start - m.Offset
			head.Length = min(4, row.Length)
			head.Reason = reason + ", restore escaped JBD2 magic from verified header"
			if head.Length == row.Length {
				return []f.Run{head}, nil
			}
			row.Offset += 4
			row.Length -= 4
			row.Physical += 4
			return []f.Run{head, row}, nil
		}
	}
	return nil, f.ErrGap
}

// Look up only targets that actually changed in the retained journal.
// Traversal never allocates entries for holes in a large sparse file.
func (s *formerFiles) alternatives(ctx context.Context, x *extentSearch, base f.View, runs []f.Run, dead uint64) error {
	when := ver.Stamp{Timeline: s.h.timeline, Order: dead - 1}
	block := s.d.block
	keys := make([]uint64, 0, len(s.changes))
	for k := range s.changes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, run := range runs {
		if run.State == f.Zero {
			if e := x.add(extentChoice{base: run}); e != nil {
				return e
			}
			continue
		}
		first := uint64(run.Physical / block)
		end := first + uint64((run.Length+block-1)/block)
		piece := func(start, size int64) f.Run {
			a := run
			a.Offset += start
			a.Physical += start
			a.Length = size
			return a
		}
		var cursor int64
		for i := sort.Search(len(keys), func(i int) bool { return keys[i] >= first }); i < len(keys) && keys[i] < end; i++ {
			no := keys[i]
			rec, e := s.h.pages.At(ctx, no, when)
			if e != nil {
				return e
			}
			if rec.State != ver.Present {
				continue
			}
			off := int64(no-first) * block
			n := min(block, run.Length-off)
			b, physical, e := s.h.read(ctx, rec.Value, block)
			if e != nil {
				return e
			}
			if off > cursor {
				if e := x.add(extentChoice{base: piece(cursor, off-cursor)}); e != nil {
					return e
				}
			}
			c := extentChoice{base: piece(off, n)}
			a, ok, e := f.Exact(ctx, base, c.base.Offset, n)
			if e != nil {
				return e
			}
			c.log, e = s.logRuns(rec, c.base.Span, physical)
			if e != nil {
				return e
			}
			x.logged++
			if !ok || !bytes.Equal(a, b[:n]) {
				x.differences++
				c.different = x.differences
				for _, rank := range s.changes[no] {
					if rank <= dead {
						break
					}
					later, e := s.h.pages.At(ctx, no, ver.Stamp{Timeline: s.h.timeline, Order: rank})
					if e != nil {
						return e
					}
					if later.State == ver.Present {
						c.later = true
						break
					}
				}
			}
			if e = x.add(c); e != nil {
				return e
			}
			cursor = off + n
		}
		if cursor < run.Length {
			if e := x.add(extentChoice{base: piece(cursor, run.Length-cursor)}); e != nil {
				return e
			}
		}
	}
	return nil
}

func (s *formerFiles) verifyExtent(ctx context.Context, old inode, live, dead uint64, obj *f.Object) error {
	if s.target == nil || !s.target.File.Matches(*obj) || live == 0 || live >= dead || u16(old.bytes, 44) != 4 {
		return f.ErrCorrupt
	}
	tree := &priorTree{log: s.h, when: ver.Stamp{Timeline: s.h.timeline, Order: live}, verify: s.target}
	runs, e := s.d.walkMapping(ctx, old, nil, tree)
	if e != nil {
		return e
	}
	if tree.missing != 0 {
		return f.ErrGap
	}
	obj.Evidence = append(obj.Evidence, tree.trace...)
	for i, a := range runs {
		if a.State == f.Zero {
			continue
		}
		if a.State != f.Data || a.Physical%s.d.block != 0 || a.Offset%s.d.block != 0 {
			return f.ErrGap
		}
		for _, r := range s.h.mapping {
			if a.Member == r.Member && a.Physical < r.Physical+r.Length && r.Physical < a.Physical+a.Length {
				return f.ErrCorrupt
			}
		}
		runs[i].Reason = "current bytes at pre-deletion extent, ownership unproven"
	}
	x := extentSearch{vol: s.vol, want: s.target.File}
	if ok, e := x.try(ctx, obj, runs, "current bytes at original positions", false); e != nil || ok {
		return e
	}
	tmp := *obj
	tmp.Runs = runs
	base, e := s.vol.MapObject("prior-data", tmp)
	if e != nil {
		return e
	}
	if e = s.alternatives(ctx, &x, base, runs, dead); e != nil {
		return e
	}
	return x.search(ctx, obj)
}
