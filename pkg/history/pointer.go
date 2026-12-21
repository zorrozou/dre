package history

import (
	"bytes"
	"context"
	"slices"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Pointer describes one independently checkable logical unit. A leaf has
// complete physical Copies. An interior node has alternative Routes, each
// covering the parent's exact span with ordered child pointers. Check sees
// private bytes. A reason rejects the copy; an error aborts all processing.
type Pointer struct {
	ID     string
	Birth  Stamp
	Span   f.Span
	Copies []f.Run
	Routes [][]*Pointer
	Check  func(context.Context, []byte) (reason string, err error)
}

// PointerProof preserves rejected and unavailable alternatives, separate
// from the selected physical recipe. Choice is zero-based or -1.
type PointerProof struct {
	ID     string
	Birth  Stamp
	Span   f.Span
	State  State
	Choice int
	Copies []f.ReplicaProof
	Routes []RouteProof
}

type RouteProof struct {
	Parts  []PointerProof
	State  State
	Reason string
}

// PointerRead holds bytes only for an unambiguous, fully validated unit.
// Runs are ordered in the caller's logical byte space.
type PointerRead struct {
	Proof PointerProof
	Bytes []byte
	Runs  []f.Run
}

type pointerPlan struct {
	vol    f.Volume
	seen   map[string]bool
	runs   []f.Run
	work   int64
	copies int
}

// Freeze the complete bounded tree before invoking readers or verifiers.
// A repeated logical unit in a file belongs to a separate read. Within
// one verification unit we require distinct physical witnesses.
func (q *pointerPlan) freeze(ctx context.Context, p *Pointer, upper Stamp, depth int) (*Pointer, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if depth > 64 || len(q.seen) >= 4096 {
		return nil, f.ErrBudget
	}
	if p == nil || p.Check == nil || !p.Span.Valid() || p.ID == "" || !f.ValidText(p.ID, 256) || p.Birth.Timeline != upper.Timeline {
		return nil, f.ErrRange
	}
	if p.Birth.Order > upper.Order || q.seen[p.ID] {
		return nil, f.ErrCorrupt
	}
	q.seen[p.ID] = true
	if (len(p.Copies) == 0) == (len(p.Routes) == 0) {
		return nil, f.ErrRange
	}
	n := max(len(p.Copies), len(p.Routes))
	if n > 64 || p.Span.Length > 16<<20 || p.Span.Length > ((128<<20)-q.work)/int64(n) {
		return nil, f.ErrBudget
	}
	q.work += int64(n) * p.Span.Length
	out := *p
	if len(p.Copies) != 0 {
		q.copies += n
		if q.copies > 65536 {
			return nil, f.ErrBudget
		}
		if e := q.vol.CheckReplicas(p.Span, p.Copies); e != nil {
			return nil, e
		}
		out.Copies = slices.Clone(p.Copies)
		for _, r := range p.Copies {
			if r.State == f.Data {
				q.runs = append(q.runs, r)
			}
		}
		return &out, nil
	}
	out.Routes = make([][]*Pointer, len(p.Routes))
	for i, route := range p.Routes {
		if len(route) > 4096-len(q.seen) {
			return nil, f.ErrBudget
		}
		cursor := p.Span.Offset
		for _, part := range route {
			if part == nil || !p.Span.Contains(part.Span) || part.Span.Offset != cursor {
				return nil, f.ErrCorrupt
			}
			child, e := q.freeze(ctx, part, p.Birth, depth+1)
			if e != nil {
				return nil, e
			}
			out.Routes[i] = append(out.Routes[i], child)
			cursor = part.Span.End()
		}
		if cursor != p.Span.End() {
			return nil, f.ErrCorrupt
		}
	}
	return &out, nil
}

// ReadPointer validates an already parsed tree at a committed instant. The
// format supplies logical birth ranks in a common timeline, independently
// authenticated headers, device bindings and a whole-unit check per node.
// A failed route can be replaced only by a complete agreeing route. Conflicts
// propagate. No mixing unverified fragments and no majority rule.
func ReadPointer[T comparable](ctx context.Context, v f.Volume, pin Pin[T], root *Pointer) (PointerRead, error) {
	if e := ctx.Err(); e != nil {
		return PointerRead{}, e
	}
	if pin.State() != Present || v.ID() == "" {
		return PointerRead{}, f.ErrRange
	}
	q := pointerPlan{vol: v, seen: map[string]bool{}}
	p, e := q.freeze(ctx, root, pin.Stamp(), 1)
	if e != nil {
		return PointerRead{}, e
	}
	sort.Slice(q.runs, func(i, j int) bool {
		a, b := q.runs[i], q.runs[j]
		if a.Member != b.Member {
			return a.Member < b.Member
		}
		return a.Physical < b.Physical
	})
	for i := 1; i < len(q.runs); i++ {
		a, b := q.runs[i-1], q.runs[i]
		if a.Member == b.Member && a.Physical+a.Length > b.Physical {
			return PointerRead{}, f.ErrCorrupt
		}
	}
	out, e := p.read(ctx, v)
	if e != nil {
		return PointerRead{}, e
	}
	if e = ctx.Err(); e != nil {
		return PointerRead{}, e
	}
	return out, nil
}

func (p *Pointer) read(ctx context.Context, v f.Volume) (PointerRead, error) {
	if e := ctx.Err(); e != nil {
		return PointerRead{}, e
	}
	out := PointerRead{}
	proof := &out.Proof
	*proof = PointerProof{ID: p.ID, Birth: p.Birth, Span: p.Span, Choice: -1, State: Unavailable}
	if len(p.Copies) > 0 {
		set, e := v.ReadReplicas(ctx, p.Span, p.Copies, func(ctx context.Context, _ f.Run, b []byte) (string, error) { return p.Check(ctx, b) })
		if e != nil {
			return PointerRead{}, e
		}
		proof.Copies = set.Proofs
		if set.Conflict {
			proof.State = Conflict
		} else if set.Usable > 0 {
			proof.State = Present
			for i, r := range set.Proofs {
				if r.Verdict == f.ReplicaChecked {
					proof.Choice = i
					break
				}
			}
			out.Bytes, out.Runs = set.Bytes, []f.Run{set.Source}
		}
		return out, nil
	}
	for i, route := range p.Routes {
		if e := ctx.Err(); e != nil {
			return PointerRead{}, e
		}
		rp := RouteProof{State: Present}
		var runs []f.Run
		data := make([]byte, 0, p.Span.Length)
		for _, part := range route {
			child, e := part.read(ctx, v)
			if e != nil {
				return PointerRead{}, e
			}
			rp.Parts = append(rp.Parts, child.Proof)
			if child.Proof.State == Conflict {
				rp.State = Conflict
			}
			if child.Proof.State != Present && rp.State == Present {
				rp.State = Unavailable
			}
			if rp.State == Present {
				runs = append(runs, child.Runs...)
				data = append(data, child.Bytes...)
			}
		}
		if rp.State == Present {
			if e := ctx.Err(); e != nil {
				return PointerRead{}, e
			}
			why, e := p.Check(ctx, slices.Clone(data))
			if e != nil {
				return PointerRead{}, e
			}
			if !f.ValidText(why, 1024) {
				return PointerRead{}, f.ErrCorrupt
			}
			if why != "" {
				rp.State, rp.Reason = Unavailable, why
			}
		}
		proof.Routes = append(proof.Routes, rp)
		switch {
		case proof.State == Conflict || rp.State == Conflict || proof.State == Present && rp.State == Present && !bytes.Equal(out.Bytes, data):
			proof.State, proof.Choice = Conflict, -1
			out.Bytes, out.Runs = nil, nil
		case rp.State == Present && proof.State == Unavailable:
			proof.State, proof.Choice = Present, i
			out.Bytes, out.Runs = data, runs
		}
	}
	return out, nil
}
