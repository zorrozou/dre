// Package content provides a bounded, read-only byte view. Missing ranges carry
// evidence, never implicit bytes. No caller receives the underlying device.
package content

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

type Piece struct {
	c.Extent
	Bytes []byte
}

// View lends each Piece's bytes only for the duration of its callback.
// Copy any bytes retained after the callback returns.
type View interface {
	Descriptor() c.ViewDescriptor
	Read(context.Context, c.Span, func(Piece) error) error
}

type Source struct {
	src   io.ReaderAt
	id    string
	desc  c.ViewDescriptor
	gaps  []c.Span
	meter *Meter
	pacer *readPacer
	chunk int64
}

// Normalize merges adjacent loss ranges and rejects overlaps or out-of-grant ranges.
func Normalize(bound c.Span, spans []c.Span) ([]c.Span, error) {
	v := append([]c.Span(nil), spans...)
	sort.Slice(v, func(i, j int) bool { return v[i].Offset < v[j].Offset })
	var out []c.Span
	for _, s := range v {
		if !bound.Contains(s) {
			return nil, c.ErrRange
		}
		if n := len(out); n != 0 {
			last := &out[n-1]
			if last.End() > s.Offset {
				return nil, fmt.Errorf("%w: overlapping gaps", c.ErrRange)
			}
			if last.End() == s.Offset {
				last.Length += s.Length
				continue
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// NewSource takes a private ReaderAt. A Source belongs to one job coordinator.
func NewSource(r io.ReaderAt, id string, d c.ViewDescriptor, gaps []c.Span, chunk, limit int64) (*Source, error) {
	return NewMeteredSource(r, id, d, gaps, chunk, NewMeter(limit))
}
func NewMeteredSource(r io.ReaderAt, id string, d c.ViewDescriptor, gaps []c.Span, chunk int64, meter *Meter) (*Source, error) {
	if r == nil || id == "" || d.ID == "" || !d.Read.Valid() || chunk < 1 || chunk > 16<<20 || meter == nil || meter.limit < 0 {
		return nil, c.ErrRange
	}
	normalized, err := Normalize(d.Read, gaps)
	if err != nil {
		return nil, err
	}
	d.Parents = append([]string(nil), d.Parents...)
	return &Source{src: r, id: id, desc: d, gaps: normalized, chunk: chunk, meter: meter, pacer: meter.pace[id]}, nil
}
func (s *Source) Descriptor() c.ViewDescriptor {
	v := s.desc
	v.Parents = append([]string(nil), v.Parents...)
	return v
}
func (s *Source) ReadBytes() int64 { return s.meter.ReadBytes() }

// Read emits contiguous spans in order. The callback must copy bytes it retains.
func (s *Source) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	if emit == nil || !s.desc.Read.Contains(w) {
		return c.ErrRange
	}
	i := sort.Search(len(s.gaps), func(i int) bool { return s.gaps[i].End() > w.Offset })
	if err := ctx.Err(); err != nil {
		return err
	}
	size := min(w.Length, s.chunk)
	var buf []byte
	if r := s.meter.scratch; r != nil && size >= minScratch && size <= maxScratch {
		buf = r.borrow(size)
		defer r.release(buf)
	} else {
		buf = make([]byte, size)
	}
	var faults readFailures
	for p := w.Offset; p < w.End(); {
		if err := ctx.Err(); err != nil {
			return err
		}
		stop := w.End()
		ext := c.Extent{SourceID: s.id, Physical: p, Span: c.Span{Offset: p}, State: c.Data}
		if i < len(s.gaps) {
			g := s.gaps[i]
			if g.Offset <= p {
				ext.State = c.Missing
				ext.Reason = "declared gap"
				ext.Length = min(g.End(), stop) - p
				if err := emit(Piece{Extent: ext}); err != nil {
					return err
				}
				p += ext.Length
				i++
				continue
			}
			stop = min(stop, g.Offset)
		}
		want, err := s.meter.reserve(faults.next(p, min(s.chunk, stop-p)))
		if err != nil {
			return err
		}
		if s.pacer != nil {
			if err := s.pacer.wait(ctx, want); err != nil {
				// No physical request was issued while waiting.
				s.meter.refund(want)
				return err
			}
		}
		n, err := s.src.ReadAt(buf[:want:want], p)
		if n < 0 || int64(n) > want {
			// With no trustworthy count, keep the reservation and stop.
			return fmt.Errorf("invalid read count: %d", n)
		}
		s.meter.refund(want - int64(n))
		if n > 0 {
			faults.probe = false
			ext.Length = int64(n)
			if e := emit(Piece{Extent: ext, Bytes: buf[:n:n]}); e != nil {
				return e
			}
			p += int64(n)
		}
		if int64(n) == want {
			continue
		}
		if n > 0 {
			continue
		} // retry only the unread suffix, including after short reads
		if err == nil {
			return io.ErrNoProgress
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		ext.State = c.Unreadable
		ext.Length = want
		ext.Reason = "read error"
		if errors.Is(err, io.EOF) {
			ext.Reason = "short source"
		} else if faults.split(p, want) {
			continue
		}
		if e := emit(Piece{Extent: ext}); e != nil {
			return e
		}
		p += ext.Length
	}
	return nil
}

// AppendExtent joins adjacent pieces with identical evidence. Synthetic gaps
// and known zeros have no physical address. Source-backed pieces must also
// be adjacent on the same device.
func AppendExtent(dst []c.Extent, x c.Extent) []c.Extent {
	if len(dst) > 0 {
		a := &dst[len(dst)-1]
		logicalOnly := a.SourceID == "" && a.Physical == 0 && x.Physical == 0 && (a.State == c.Zero || a.State == c.AssumedZero || a.State == c.Missing || a.State == c.Unreadable || a.State == c.Rebuilt && a.Derivation != nil)
		if a.Decoding == nil && x.Decoding == nil && sameMapping(a.Mapping, x.Mapping, a.Length) && sameDerivation(a.Derivation, x.Derivation, a.Length) && a.State == x.State && a.Reason == x.Reason && a.SourceID == x.SourceID && a.End() == x.Offset && (logicalOnly || a.Physical+a.Length == x.Physical) {
			a.Length += x.Length
			return dst
		}
	}
	return append(dst, x)
}

// Two derived pieces coalesce only when all inputs advance together.
// Never let callback chunk size erase a change of mirror or parity source.
func sameDerivation(a, b *c.Derivation, n int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.View != b.View || a.Method != b.Method || len(a.Inputs) != len(b.Inputs) {
		return false
	}
	if (a.Stripe == nil) != (b.Stripe == nil) {
		return false
	}
	if a.Stripe != nil {
		pos := *a.Stripe
		pos.Logical += n
		if pos != *b.Stripe {
			return false
		}
	}
	for i, x := range a.Inputs {
		if x.SourceID != "" {
			x.Physical += n
		}
		y := b.Inputs[i]
		if !sameMapping(x.Mapping, y.Mapping, n) {
			return false
		}
		x.Mapping, y.Mapping = nil, nil
		if x != y {
			return false
		}
	}
	return true
}

// Segment maps a logical extent to a parent view. An absent parent is legal
// only for a known zero or an explicitly missing range.
type Segment struct {
	Historical bool
	Logical    c.Span
	Parent     View
	Physical   int64
	State      c.State
	Reason     string
}
type Mapped struct {
	desc  c.ViewDescriptor
	parts []Segment
}

func NewMapped(d c.ViewDescriptor, ss []Segment) (*Mapped, error) {
	if !d.Read.Valid() || d.ID == "" {
		return nil, c.ErrRange
	}
	d.Parents = nil
	cursor := d.Read.Offset
	for _, s := range ss {
		if s.Logical.Offset != cursor || !d.Read.Contains(s.Logical) {
			return nil, c.ErrRange
		}
		switch s.State {
		case c.Data, c.Rebuilt, c.Inferred:
			if s.Parent == nil || !s.Parent.Descriptor().Read.Contains(c.Span{Offset: s.Physical, Length: s.Logical.Length}) {
				return nil, c.ErrRange
			}
			d.Parents = append(d.Parents, s.Parent.Descriptor().ID)
		case c.Zero, c.Missing, c.Unreadable, c.AssumedZero:
			if s.Parent != nil {
				return nil, c.ErrRange
			}
		default:
			return nil, c.ErrRange
		}
		cursor = s.Logical.End()
	}
	if cursor != d.Read.End() {
		return nil, c.ErrRange
	}
	return &Mapped{desc: d, parts: append([]Segment(nil), ss...)}, nil
}
func (m *Mapped) Descriptor() c.ViewDescriptor {
	d := m.desc
	d.Parents = append([]string(nil), d.Parents...)
	return d
}
func (m *Mapped) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	if !m.desc.Read.Contains(w) {
		return c.ErrRange
	}
	i := sort.Search(len(m.parts), func(i int) bool { return m.parts[i].Logical.End() > w.Offset })
	for ; i < len(m.parts) && m.parts[i].Logical.Offset < w.End(); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		s := m.parts[i]
		first := max(w.Offset, s.Logical.Offset)
		n := min(w.End(), s.Logical.End()) - first
		if s.Parent == nil {
			if Tracing(ctx) {
				if err := MappedVirtual(ctx, c.Mapping{View: m.desc.ID, Kind: "virtual", Logical: first}, n, s.State, s.Reason, emit); err != nil {
					return err
				}
				continue
			}
			if err := virtual(ctx, c.Span{Offset: first, Length: n}, s.State, s.Reason, emit); err != nil {
				return err
			}
			continue
		}
		base := s.Physical + (first - s.Logical.Offset)
		err := forward(ctx, s.Parent, c.Span{Offset: base, Length: n}, first, func(p Piece) error {
			if Tracing(ctx) {
				kind := m.desc.Kind
				if kind == "" {
					kind = "segment"
				}
				p.Mapping = &c.Mapping{View: m.desc.ID, Kind: kind, Logical: p.Offset, Parent: s.Parent.Descriptor().ID, Address: base + (p.Offset - first), Next: p.Mapping}
			}
			if s.Historical && currentOnly(p.Extent) {
				p.Bytes = nil
				p.State = c.Missing
				p.Reason = HistoricalGap
			} else if (p.State == c.Data || p.State == c.Rebuilt || p.State == c.Zero) && s.State != c.Data {
				p.State = s.State
				p.Reason = s.Reason
			}
			return emit(p)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
