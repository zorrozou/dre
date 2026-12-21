package catalog

import (
	"context"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// LocateAt checks one actual signature hit. Both production and the
// external harness use the suffix and exact zero-based views in this order.
// The caller already matched a.Bytes at origin+a.Offset. Never call Open.
func LocateAt(ctx context.Context, d f.LocatingDriver, view f.View, a c.Anchor, origin int64) (c.Span, f.Probe, error) {
	bound := view.Descriptor().Read
	if origin < bound.Offset || origin >= bound.End() {
		return c.Span{}, f.Probe{}, f.ErrRange
	}
	suffix, e := volumeSlice(view, c.Span{Offset: origin, Length: bound.End() - origin})
	if e != nil {
		return c.Span{}, f.Probe{}, e
	}
	size, e := d.Locate(ctx, suffix)
	if e != nil || size == 0 {
		return c.Span{}, f.Probe{}, e
	}
	region := c.Span{Offset: origin, Length: size}
	// An anchor found in adjacent data must never authorize a shorter span.
	if !bound.Contains(region) || !(c.Span{Length: size}).Contains(c.Span{Offset: a.Offset, Length: int64(len(a.Bytes))}) {
		return c.Span{}, f.Probe{}, f.ErrRange
	}
	exact, e := volumeSlice(view, region)
	if e != nil {
		return c.Span{}, f.Probe{}, e
	}
	p, e := d.Probe(ctx, exact)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return c.Span{}, f.Probe{}, e
	}
	if p.BlockSize <= 0 || CheckProbe(p) != nil {
		return c.Span{}, f.Probe{}, f.ErrCorrupt
	}
	return region, p, nil
}

func volumeSlice(v f.View, w c.Span) (f.Volume, error) {
	sub, e := f.Slice(v, fmt.Sprintf("volume-%x-%x", w.Offset, w.Length), w)
	if e != nil {
		return f.Volume{}, e
	}
	return Volume(sub)
}
