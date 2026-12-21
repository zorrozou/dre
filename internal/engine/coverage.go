package engine

import (
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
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
	if p.State == c.Inferred || p.State == c.AssumedZero {
		return c.ErrCorrupt
	}
	special, err := content.Tally(v, p)
	if err != nil {
		return err
	}
	refs := 0
	if p.Derivation != nil {
		refs = len(p.Derivation.Inputs)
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
