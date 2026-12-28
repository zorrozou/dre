package xfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Carry only a checked stride from a complete survey to the immediately
// following Open. Re-read every slot (including damaged or blank ones),
// corroborate AGF and AGI again, and require the same probe result.
// A resume starts with no stride hint and must redo the full survey.
type survivingDriver struct{ Driver }

var _ f.PreparedDriver = survivingDriver{}

func (cfg survivingDriver) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	if e := ctx.Err(); e != nil {
		return f.Probe{}, nil, e
	}
	if !cfg.surviving || cfg.knownStride != 0 {
		return f.Probe{}, nil, f.ErrRange
	}
	m, e := primary(v)
	if e != nil {
		return f.Probe{}, nil, e
	}
	g, p, e := cfg.geometryFor(ctx, v, m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return p, nil, e
	}
	cfg.knownStride = g.block * g.agblocks
	return p, func(ctx context.Context) (f.Scanner, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return cfg.Open(ctx, v, p)
	}, nil
}
