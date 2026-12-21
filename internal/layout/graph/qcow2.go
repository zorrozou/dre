package graph

import (
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/qcow2"
)

func (r *Resolver) imageLayer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if r == nil {
		return nil, c.ErrGrant
	}
	if s.Offset != 0 || s.Chunk != 0 || s.Length <= 0 || s.Length%512 != 0 {
		return nil, c.ErrRange
	}
	var opt c.QCOW2Options
	if s.QCOW2 != nil {
		opt.Parents = slices.Clone(s.QCOW2.Parents)
	}
	if e := qcow2.Validate(opt, s.Inputs); e != nil {
		return nil, e
	}
	d.Read = c.Span{Length: s.Length}
	d.Version = version([]string{d.Version, qcow2.Algorithm})
	if r.Context == nil {
		return &View{desc: d}, nil
	}
	if len(r.Images) >= 32 {
		return nil, c.ErrBudget
	}
	v, e := qcow2.Open(r.Context, d, parents, opt)
	if e != nil {
		return nil, e
	}
	proof := v.Proof()
	r.Images = append(r.Images, proof)
	if r.direct {
		d.Version = version(struct {
			Plan  string
			Proof c.ImageAssembly
		}{d.Version, proof})
	}
	return &View{d, v}, nil
}
