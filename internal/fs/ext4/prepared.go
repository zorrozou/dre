package ext4

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Only the optional backup method needs a full discovery pass. Keep the
// position of one validated backup and nothing else from the scan. On
// open, read it and every expected position again. Never give the offset
// from a saved job the authority to bypass a full survey.
type backupDriver struct{ Driver }

var _ f.PreparedDriver = backupDriver{}

func (cfg backupDriver) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	if err := ctx.Err(); err != nil {
		return f.Probe{}, nil, err
	}
	if !cfg.backup {
		return f.Probe{}, nil, f.ErrRange
	}
	if len(v.Members()) != 1 {
		p, e := cfg.Probe(ctx, v)
		return p, nil, e
	}
	m, e := dataMember(v)
	if e != nil {
		return f.Probe{}, nil, e
	}
	var at int64
	_, p, e := cfg.checkSecondary(ctx, m, 0, &at)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return p, nil, e
	}
	if at == 0 {
		return f.Probe{}, nil, f.ErrCorrupt
	}
	return p, func(ctx context.Context) (f.Scanner, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return cfg.open(ctx, v, p, at)
	}, nil
}
