package fsdrivertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// LocatorReport describes one known origin, not a search of the image.
// A report with a non-nil error does not prove conformance.
type LocatorReport struct {
	Driver    f.Spec
	AnchorHit bool
	Span      f.Span
	Probe     f.Probe
	ReadBytes int64
}

// CheckLocator takes a read-only fixture and an independently known volume
// span. Use Length zero at a known offset to expect no location. The fixture
// may have an arbitrary prefix and suffix. MaxReadBytes zero selects 512 MiB.
// Only a matching signature causes a Locate call, as in the engine. No file
// enumeration, host path access or writes are performed by this harness.
func CheckLocator(ctx context.Context, d f.LocatingDriver, view f.View, want f.Span, maxReadBytes int64) (r LocatorReport, err error) {
	if ctx == nil || d == nil || view == nil || maxReadBytes < 0 {
		return r, f.ErrRange
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	bound := view.Descriptor().Read
	if !bound.Valid() || want.Offset < bound.Offset || want.Offset >= bound.End() || want.Length < 0 || want.Length > 0 && !bound.Contains(want) {
		return r, f.ErrRange
	}
	if maxReadBytes == 0 {
		maxReadBytes = 512 << 20
	}
	reg, e := driver.New(d)
	if e != nil {
		return r, e
	}
	r.Driver = d.Spec()
	if _, _, e = reg.Resolve([]string{r.Driver.Name}); e != nil {
		return r, e
	}
	meter := &budget{left: maxReadBytes}
	defer func() {
		meter.mu.Lock()
		r.ReadBytes = meter.used
		if meter.failed != nil {
			err = fmt.Errorf("locator read: %w", meter.failed)
		}
		meter.mu.Unlock()
		if e := ctx.Err(); e != nil {
			err = e
		}
	}()
	anchor, e := driver.LocatorAnchor(r.Driver, d)
	if e != nil {
		return r, e
	}
	// An absent or unreadable signature is not an invitation to interpret
	// nearby data. Do not charge a scan of the entire fixture.
	if anchor.Offset <= bound.End()-want.Offset {
		marker := f.Span{Offset: want.Offset + anchor.Offset, Length: int64(len(anchor.Bytes))}
		if bound.Contains(marker) {
			input := &observed{v: view, bound: view.Descriptor(), b: meter}
			b, ok, e := f.Exact(ctx, input, marker.Offset, marker.Length)
			if e != nil {
				return r, e
			}
			r.AnchorHit = ok && bytes.Equal(anchor.Bytes, b)
		}
	}
	if r.AnchorHit {
		var prior locationAttempt
		for i := 0; i < 2; i++ {
			l := &watchedLocator{LocatingDriver: d, meter: meter}
			span, p, e := catalog.LocateAt(ctx, l, view, anchor, want.Offset)
			if e != nil {
				return r, fmt.Errorf("location: %w", e)
			}
			if i != 0 && (span != r.Span || p != r.Probe || l.attempt != prior) {
				return r, fmt.Errorf("%w: inconsistent location or exact probe", f.ErrCorrupt)
			}
			r.Span, r.Probe, prior = span, p, l.attempt
		}
	}
	if want.Length == 0 && r.Span.Valid() || want.Length > 0 && r.Span != want {
		return r, fmt.Errorf("%w: expected location %v, found %v, signature matched %t", f.ErrCorrupt, want, r.Span, r.AnchorHit)
	}
	again, e := driver.LocatorAnchor(r.Driver, d)
	if e != nil {
		return r, e
	}
	if r.Driver != d.Spec() || !reflect.DeepEqual(again, anchor) {
		return r, fmt.Errorf("%w: unstable locator identity or anchor", f.ErrCorrupt)
	}
	return r, nil
}

// Wrap the rebased views rather than their common parent to detect a
// driver that swallows an out-of-range read on the shorter exact slice.
type locationAttempt struct {
	size  int64
	probe f.Probe
}
type watchedLocator struct {
	f.LocatingDriver
	meter   *budget
	attempt locationAttempt
}

func (l *watchedLocator) Locate(ctx context.Context, v f.Volume) (int64, error) {
	bounded, e := l.meter.watch(l.LocatingDriver, v)
	if e != nil {
		return 0, e
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = l.LocatingDriver.Locate(stopped, bounded); !errors.Is(e, context.Canceled) {
		return 0, fmt.Errorf("%w: Locate ignored cancellation", f.ErrCorrupt)
	}
	size, e := l.LocatingDriver.Locate(ctx, bounded)
	l.attempt.size = size
	return size, e
}
func (l *watchedLocator) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	bounded, e := l.meter.watch(l.LocatingDriver, v)
	if e != nil {
		return f.Probe{}, e
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = l.LocatingDriver.Probe(stopped, bounded); !errors.Is(e, context.Canceled) {
		return f.Probe{}, fmt.Errorf("%w: Probe ignored cancellation", f.ErrCorrupt)
	}
	p, e := l.LocatingDriver.Probe(ctx, bounded)
	l.attempt.probe = p
	if e == nil {
		e = catalog.CheckProbe(p)
	}
	return p, e
}
