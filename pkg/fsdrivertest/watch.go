package fsdrivertest

import (
	"context"
	"sync"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// These counters measure calls at the driver's logical input boundary,
// including retries and reopens. Physical source I/O can be different.
type budget struct {
	mu         sync.Mutex
	left, used int64
	failed     error
}

func (b *budget) charge(valid bool, n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failed != nil {
		return b.failed
	}
	switch {
	case !valid || n < 1:
		b.failed = f.ErrRange
	case n > b.left:
		b.failed = f.ErrBudget
	default:
		b.left -= n
		b.used += n
	}
	return b.failed
}

type observed struct {
	v     f.View
	bound f.Descriptor
	b     *budget
}

func (v *observed) Descriptor() f.Descriptor {
	d := v.bound
	d.Parents = append([]string(nil), d.Parents...)
	return d
}

func (v *observed) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if ctx == nil || emit == nil {
		return f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := v.b.charge(v.bound.Read.Contains(w), w.Length); e != nil {
		return e
	}
	return v.v.Read(ctx, w, emit)
}

func (b *budget) watch(d f.Driver, vol f.Volume) (f.Volume, error) {
	m := vol.Members()
	slots := make([]f.Slot, 0, len(m))
	for i, r := range m {
		slots = append(slots, f.Slot{ID: r.ID, Role: r.Role, Size: r.Size, Missing: r.View == nil})
		if r.View != nil {
			m[i].View = &observed{v: r.View, bound: r.View.Descriptor(), b: b}
		}
	}
	if md, ok := d.(f.MultiDevice); ok {
		if err := md.ValidateMembers(slots); err != nil {
			return f.Volume{}, err
		}
	} else if len(m) != 1 || m[0].View == nil {
		return f.Volume{}, f.ErrRange
	}
	return f.NewVolume(vol.ID(), vol.Version(), m)
}
