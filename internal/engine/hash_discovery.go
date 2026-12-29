package engine

import (
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// hashDiscovery borrows exactly the pieces consumed by the mandatory
// fingerprint pass. No bytes or markers are committed until the normal
// source, loss-map, layout and job admission checks have succeeded.
type hashDiscovery struct {
	refresh  *carve.Refresh
	request  c.Request
	drivers  []driver.Driver
	markers  carve.Markers
	limit    error
	complete bool
}

// observedInput links the existing search and fingerprint consumers
// without materializing the grant or replacing the metered view.
type observedInput struct {
	content.View
	observe func(content.Piece) error
	read    bool
}

func (v *observedInput) Read(ctx context.Context, w c.Span, search func(content.Piece) error) error {
	if v.read || w != v.Descriptor().Read {
		return c.ErrRange
	}
	v.read = true
	var limit error
	err := v.View.Read(ctx, w, func(p content.Piece) error {
		if err := v.observe(p); err != nil {
			return err
		}
		if limit != nil {
			return nil
		}
		err := search(p)
		if carve.MarkerLimit(err) {
			// Complete identity checks even on marker exhaustion. No
			// partial list survives this pass or becomes a saved index.
			limit = err
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	return limit
}

func (d *hashDiscovery) read(ctx context.Context, id string, v content.View, regions *carve.RegionBuilder, observe func(content.Piece) error) error {
	w := v.Descriptor().Read
	active := d != nil && id == "data"
	if active && d.complete {
		return c.ErrCorrupt
	}
	if active && d.refresh != nil {
		var err error
		d.markers, err = d.refresh.Stream(ctx, v, regions, d.request, d.drivers, observe)
		if err != nil {
			if !carve.MarkerLimit(err) {
				return err
			}
			d.limit = err
		}
		d.complete = true
		return ctx.Err()
	}
	if regions != nil {
		hash := observe
		observe = func(p content.Piece) error {
			if err := regions.Add(p); err != nil {
				return err
			}
			return hash(p)
		}
	}
	if !active {
		return v.Read(ctx, w, observe)
	}
	fan := &observedInput{View: v, observe: observe}
	q := d.request
	q.Read = w
	err := d.markers.Extend(ctx, fan, w, q.Budget.Candidates*4, q, d.drivers...)
	if err != nil {
		if !carve.MarkerLimit(err) {
			return err
		}
		d.limit = err
	}
	if !fan.read {
		return c.ErrCorrupt
	}
	d.complete = true
	return ctx.Err()
}

// Compare offsets directly to avoid serializing a second copy of a
// large marker list during resume. Include both block bounds and classification.
func sameSignatures(a, b carve.Markers) bool {
	return slices.Equal(a.Gaps, b.Gaps) && slices.EqualFunc(a.Groups, b.Groups, func(x, y carve.Group) bool {
		return x.Name == y.Name && slices.Equal(x.Runs, y.Runs) &&
			slices.Equal(x.Headers, y.Headers) && slices.Equal(x.Footers, y.Footers)
	})
}

// Re-opening already fingerprints the complete source. Require that
// pass to reproduce the same offsets before trusting a saved cursor.
func (x *run) confirmDiscovery() error {
	d, st := x.discovery, x.state
	if d == nil || !d.complete {
		return c.ErrCorrupt
	}
	w := x.view.Descriptor().Read
	if a := st.Report.Summary.CarveSelection; a != nil && a.Discovery != w {
		return c.ErrCorrupt
	}
	if st.Cursor == w.Offset {
		if st.Phase != "scan" || st.Checked != 0 || len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 ||
			len(st.Report.Candidates) != 0 || len(st.Report.Receipts) != 0 {
			return c.ErrCorrupt
		}
	} else if st.Cursor != w.End() || d.limit != nil || !sameSignatures(st.Markers, d.markers) {
		return c.ErrCorrupt
	}
	if d.limit == nil && !d.markers.MatchGaps(x.losses, w, w) {
		return c.ErrIdentity
	}
	return x.ctx.Err()
}

func (x *run) commitDiscovery() error {
	d, st := x.discovery, x.state
	if d.limit != nil {
		return d.limit
	}
	w := x.view.Descriptor().Read
	if st.Cursor == w.End() {
		return x.ctx.Err()
	}
	if err := x.ctx.Err(); err != nil {
		return err
	}
	if err := x.file.Check(); err != nil {
		return err
	}
	st.Markers = d.markers
	st.Cursor = w.End()
	st.Report.Summary.Status = "scanning"
	return x.save("batch")
}
