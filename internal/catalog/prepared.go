package catalog

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Prepare is used only for fresh discovery. A saved Probe must always be
// reopened by Driver.Open, without relying on transient driver state.
func Prepare(ctx context.Context, d f.Driver, v f.Volume) (f.Probe, f.StartScanner, error) {
	if e := ctx.Err(); e != nil {
		return f.Probe{}, nil, e
	}
	var p f.Probe
	var start f.StartScanner
	var e error
	prepared, optional := d.(f.PreparedDriver)
	if optional {
		p, start, e = prepared.Prepare(ctx, v)
	} else {
		p, e = d.Probe(ctx, v)
	}
	if e != nil {
		return f.Probe{}, nil, e
	}
	if e = ctx.Err(); e != nil {
		return f.Probe{}, nil, e
	}
	if e = CheckProbe(p); e != nil {
		return f.Probe{}, nil, e
	}
	if optional && (start != nil) != (p.Matched && p.Unsupported == "") {
		return f.Probe{}, nil, c.ErrCorrupt
	}
	return p, start, nil
}
