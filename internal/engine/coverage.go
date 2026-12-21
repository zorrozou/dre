package engine

import (
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
)

// Record exceptional ranges once, independently of how often later drivers
// and publication reread the same sectors. Bound the inline sample and mark
// any truncation. Candidate maps keep their own exact evidence.
type observation struct {
	coverage *c.Coverage
	refs     int
}

func (o *observation) add(p content.Piece) error {
	if o == nil || o.coverage == nil {
		return nil
	}
	v := o.coverage
	expected := v.Offset + v.Direct + v.Rebuilt + v.Missing + v.KnownZero
	if expected != p.Offset || !v.Span.Contains(p.Span) {
		return c.ErrCorrupt
	}
	special := true
	refs := 0
	method := ""
	if p.Derivation != nil {
		method = p.Derivation.Method
		refs = len(p.Derivation.Inputs)
	}
	switch p.State {
	case c.Data:
		v.Direct += p.Length
		if method == "mirror-fallback" {
			v.Fallback += p.Length
		} else {
			special = false
		}
	case c.Zero:
		v.KnownZero += p.Length
		special = false
	case c.Rebuilt:
		v.Rebuilt += p.Length
	case c.Unreadable, c.Missing:
		v.Missing += p.Length
		if strings.HasSuffix(method, "-conflict") {
			v.Conflict += p.Length
		}
	default:
		return c.ErrCorrupt
	}
	if !special || v.Truncated {
		return nil
	}
	n := len(v.Evidence)
	pieces := content.AppendExtent(v.Evidence, p.Extent)
	if len(pieces) > n {
		if len(pieces) > 1024 || o.refs+refs > 8192 {
			v.Truncated = true
			return nil
		}
		o.refs += refs
	}
	v.Evidence = pieces
	return nil
}
