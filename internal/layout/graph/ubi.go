package graph

import (
	"encoding/json"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/ubi"
)

func (r *Resolver) ubiLayer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if r == nil || s.UBI == nil || len(parents) != 1 || s.Offset != 0 || s.Chunk != 0 {
		return nil, c.ErrGrant
	}
	if e := ubi.Validate(*s.UBI, parents[0].Descriptor().Read.Length, s.Length); e != nil {
		return nil, e
	}
	d.Read = c.Span{Length: s.Length}
	d.Version = version([]string{d.Version, ubi.Algorithm})
	if r.Context == nil {
		return &View{desc: d}, nil
	}
	if len(r.UBI) >= 32 {
		return nil, c.ErrBudget
	}
	v, p, e := ubi.Open(r.Context, d, parents[0], *s.UBI)
	if e != nil {
		return nil, e
	}
	b, e := json.Marshal(p)
	if e != nil {
		return nil, e
	}
	r.proofBytes += len(b)
	if r.proofBytes > 8<<20 {
		return nil, c.ErrBudget
	}
	r.UBI = append(r.UBI, p)
	if r.direct {
		d.Version = version([]string{d.Version, p.MapsSHA256})
	}
	return &View{d, v}, nil
}
