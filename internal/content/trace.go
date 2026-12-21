package content

import (
	"context"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Tally checks ordering while counting each logical byte exactly once,
// independent of how many physical members contributed. The boolean
// selects the exceptional ranges retained by the job summary.
func Tally(v *c.Coverage, p Piece) (bool, error) {
	if !v.Span.Contains(p.Span) || p.Offset != v.Offset+v.Direct+v.Rebuilt+v.Decoded+v.Missing+v.KnownZero+v.Inferred {
		return false, c.ErrCorrupt
	}
	method := ""
	if p.Derivation != nil {
		method = p.Derivation.Method
	}
	special := true
	corrected, inherited := false, false
	for m, depth := p.Mapping, 0; m != nil; m, depth = m.Next, depth+1 {
		if depth >= 32 {
			return false, c.ErrCorrupt
		}
		if m.Kind == "qcow2-inherit" && !inherited {
			v.Inherited += p.Length
			inherited = true
		}
		if m.Condition == "corrected" {
			corrected = true
		}
	}
	switch p.State {
	case c.Data:
		v.Direct += p.Length
		if corrected {
			v.Corrected += p.Length
		}
		if method == "mirror-fallback" {
			v.Fallback += p.Length
		} else {
			special = corrected
		}
	case c.Zero:
		v.KnownZero += p.Length
		special = false
	case c.Rebuilt:
		v.Rebuilt += p.Length
	case c.Decoded:
		if !Decoded(p.Extent) {
			return false, c.ErrCorrupt
		}
		v.Decoded += p.Length
	case c.Inferred, c.AssumedZero:
		v.Inferred += p.Length
	case c.Unreadable, c.Missing:
		v.Missing += p.Length
		if strings.HasSuffix(method, "-conflict") {
			v.Conflict += p.Length
		}
	default:
		return false, c.ErrCorrupt
	}
	return special, nil
}

// A user driver may reuse callback buffers. Detach both the range mapping
// and all contributor mappings before allowing the next callback.
func ownMapping(m *c.Mapping) *c.Mapping {
	var result *c.Mapping
	link := &result
	for ; m != nil; m = m.Next {
		x := *m
		*link = &x
		link = &x.Next
	}
	return result
}

func ownedTrace(x c.Extent) (c.Extent, int, error) {
	if !ValidMapping(x.Mapping, x.Length) {
		return c.Extent{}, 0, c.ErrCorrupt
	}
	x.Mapping = ownMapping(x.Mapping)
	refs := 0
	if x.Decoding != nil {
		if x.State != c.Decoded && x.State != c.Missing || x.State == c.Decoded && !Decoded(x) || len(x.Decoding.Inputs) > maxUnitProof {
			return c.Extent{}, 0, c.ErrCorrupt
		}
		u := *x.Decoding
		u.Inputs = slices.Clone(u.Inputs)
		for i, p := range u.Inputs {
			if p.Decoding != nil {
				return c.Extent{}, 0, c.ErrCorrupt
			}
			v, n, err := ownedTrace(p)
			if err != nil {
				return c.Extent{}, 0, err
			}
			refs += n + 1
			if refs > maxUnitProof {
				return c.Extent{}, 0, c.ErrBudget
			}
			u.Inputs[i] = v
		}
		x.Decoding = &u
	}
	if x.Derivation != nil {
		d := *x.Derivation
		if len(d.Inputs) == 0 || len(d.Inputs) > 256 || d.View == "" || d.Method == "" {
			return c.Extent{}, 0, c.ErrCorrupt
		}
		if d.Stripe != nil {
			x := *d.Stripe
			d.Stripe = &x
		}
		d.Inputs = slices.Clone(d.Inputs)
		for i := range d.Inputs {
			a := &d.Inputs[i]
			if !ValidMapping(a.Mapping, x.Length) || a.State == c.Data && (a.SourceID == "" || !(c.Span{Offset: a.Physical, Length: x.Length}).Valid()) {
				return c.Extent{}, 0, c.ErrCorrupt
			}
			a.Mapping = ownMapping(a.Mapping)
		}
		x.Derivation = &d
		refs = len(d.Inputs)
	}
	if x.State == c.Rebuilt && !Reconstructed(x) || x.State == c.Data && (x.SourceID == "" || !(c.Span{Offset: x.Physical, Length: x.Length}).Valid()) {
		return c.Extent{}, 0, c.ErrCorrupt
	}
	return x, refs, nil
}

func Trace(ctx context.Context, v View, w c.Span) (c.Coverage, error) {
	if v == nil || ctx == nil || !v.Descriptor().Read.Contains(w) {
		return c.Coverage{}, c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return c.Coverage{}, err
	}
	ctx = context.WithValue(ctx, traceKey{}, true)
	out := c.Coverage{Span: w}
	refs := 0
	err := forward(ctx, v, w, w.Offset, func(p Piece) error {
		if _, err := Tally(&out, p); err != nil {
			return err
		}
		ext, n, err := ownedTrace(p.Extent)
		if err != nil {
			return err
		}
		before := len(out.Evidence)
		out.Evidence = AppendExtent(out.Evidence, ext)
		if len(out.Evidence) > before {
			refs += n
			if len(out.Evidence) > 32768 || refs > 65536 {
				return c.ErrBudget
			}
		}
		return nil
	})
	if err != nil {
		return c.Coverage{}, err
	}
	if err = ctx.Err(); err != nil {
		return c.Coverage{}, err
	}
	return out, nil
}

type traceKey struct{}

// Tracing enables intermediate edges only for an explicit range trace.
// Normal reads retain terminal evidence and mandatory version choices.
func Tracing(ctx context.Context) bool { return ctx.Value(traceKey{}) == true }
