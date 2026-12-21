package graph

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/md"
)

// Resolver is per invocation. A nil context is metadata-free planning.
// Runtime observations must be compared with the checkpoint on replay.
type Resolver struct {
	Context    context.Context
	Assemblies []c.Assembly
}

func (r *Resolver) mdLayer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: use layout.OpenMD for already authorized views", c.ErrGrant)
	}
	if s.Length < 0 || s.Offset != 0 || s.Chunk != 0 {
		return nil, c.ErrRange
	}
	var opt c.MDOptions
	if s.MD != nil {
		opt = *s.MD
	}
	if e := md.ValidateOptions(opt); e != nil {
		return nil, e
	}
	d.Read = c.Span{Length: s.Length}
	if s.Length == 0 {
		// Plan a conservative ceiling without probing metadata. The top-level
		// grant can only contract after the actual array has been identified.
		var bound int64
		add := func(n int64) error {
			if n <= 0 || n > math.MaxInt64-bound {
				return c.ErrRange
			}
			bound += n
			return nil
		}
		if len(opt.MemberBytes) > 0 {
			for _, size := range opt.MemberBytes {
				if e := add(size); e != nil {
					return nil, e
				}
			}
		} else {
			for _, p := range parents {
				if e := add(p.Descriptor().Read.Length); e != nil {
					return nil, e
				}
			}
		}
		d.Read.Length = bound
		d.Kind = "md-ceiling"
	}
	d.Version = version([]string{d.Version, md.Algorithm})
	if r.Context == nil {
		return &View{desc: d}, nil
	}
	if len(r.Assemblies) >= 64 {
		return nil, c.ErrBudget
	}
	var inputs []md.Input
	for _, parent := range parents {
		inputs = append(inputs, md.Input{ID: parent.Descriptor().ID, View: parent})
	}
	v, proof, e := md.Open(r.Context, d, inputs, opt, s.Length)
	if e != nil {
		return nil, e
	}
	if proof.Length > d.Read.Length {
		return nil, fmt.Errorf("%w: array exceeds planned ceiling, supply a checked logical length", c.ErrGrant)
	}
	r.Assemblies = append(r.Assemblies, proof)
	if s.Length == 0 {
		return &View{desc: d, reader: v}, nil
	}
	return v, nil
}

func cloneLayer(s c.LayerSpec) (c.LayerSpec, error) {
	s.Inputs = slices.Clone(s.Inputs)
	if s.MD != nil {
		if s.Kind != "md" {
			return s, c.ErrGrant
		}
		opt := *s.MD
		opt.MemberBytes = slices.Clone(opt.MemberBytes)
		s.MD = &opt
	}
	if s.Kind == "md" {
		slices.Sort(s.Inputs)
	}
	return s, nil
}
