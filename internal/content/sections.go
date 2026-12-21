package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Section describes one logical range. A single column is linear. Multiple
// columns store consecutive units in round-robin order, restarting at the
// section boundary. The last row may be partial.
type Section struct {
	Logical c.Span
	Unit    int64
	Columns []Column
}

// Column addresses bytes in a member's own authorized view. Known zeros
// and unavailable columns must be explicitly justified and have no member.
type Column struct {
	Member   string
	Physical int64
	State    c.State
	Reason   string
}

// MapMember separates declared member geometry from its availability.
type MapMember struct {
	Size    int64
	Version string
	View    View
}

// AddressMap evaluates sections without materializing one object per stripe.
type AddressMap struct {
	desc     c.ViewDescriptor
	sections []Section
	inputs   map[string]MapMember
}

func mapText(s string) bool {
	return len(s) > 0 && len(s) <= 1024 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// columnSize computes the exact capacity required for the last partial row.
// All products are bounded by length. Extra columns are not permitted.
func columnSize(length, unit, width, i int64) int64 {
	if width == 1 {
		return length
	}
	full, tail := length/unit, length%unit
	n := (full / width) * unit
	if i < full%width {
		n += unit
	} else if i == full%width {
		n += tail
	}
	return n
}

// NewAddressMap validates and freezes the complete table before any I/O.
func NewAddressMap(d c.ViewDescriptor, inputs map[string]MapMember, sections []Section) (*AddressMap, error) {
	if !d.Read.Valid() || !mapText(d.ID) || !mapText(d.Version) || len(sections) == 0 {
		return nil, c.ErrRange
	}
	if len(sections) > 65536 || len(inputs) > 4096 {
		return nil, c.ErrBudget
	}
	d.Parents = nil
	m := &AddressMap{sections: make([]Section, 0, len(sections)), inputs: make(map[string]MapMember)}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	next := d.Read.Offset
	columns := 0
	for _, s := range sections {
		width := len(s.Columns)
		if width < 1 || width > 256 || s.Logical.Offset != next || !d.Read.Contains(s.Logical) || width == 1 && s.Unit != 0 || width > 1 && s.Unit < 1 {
			return nil, c.ErrRange
		}
		columns += width
		if columns > 1<<18 {
			return nil, c.ErrBudget
		}
		for i, col := range s.Columns {
			size := columnSize(s.Logical.Length, s.Unit, int64(width), int64(i))
			if size <= 0 {
				return nil, c.ErrRange
			}
			switch col.State {
			case c.Data:
				if !mapText(col.Member) || col.Reason != "" {
					return nil, c.ErrCorrupt
				}
				p, ok := inputs[col.Member]
				if !ok || p.Size <= 0 || !mapText(p.Version) || col.Physical < 0 || col.Physical > p.Size-size {
					return nil, c.ErrRange
				}
				if _, seen := m.inputs[col.Member]; !seen {
					parent := c.ViewDescriptor{}
					if p.View != nil {
						parent = p.View.Descriptor()
						if parent.Read != (c.Span{Length: p.Size}) || !mapText(parent.ID) || !mapText(parent.Version) {
							return nil, c.ErrRange
						}
					}
					binding := struct {
						Name, Version, ID, SourceVersion string
						Size                             int64
						Missing                          bool
					}{col.Member, p.Version, parent.ID, parent.Version, p.Size, p.View == nil}
					if err := enc.Encode(binding); err != nil {
						return nil, err
					}
					d.Parents = append(d.Parents, col.Member)
					m.inputs[col.Member] = p
				}
			case c.Missing, c.Unreadable, c.Zero:
				if col.Physical != 0 || col.Member != "" || !mapText(col.Reason) {
					return nil, c.ErrCorrupt
				}
			default:
				return nil, c.ErrCorrupt
			}
		}
		s.Columns = slices.Clone(s.Columns)
		if err := enc.Encode(s); err != nil {
			return nil, err
		}
		m.sections = append(m.sections, s)
		next = s.Logical.End()
	}
	if next != d.Read.End() {
		return nil, c.ErrRange
	}
	d.Version = "sections/1/" + hex.EncodeToString(h.Sum(nil))
	m.desc = d
	return m, nil
}

func (m *AddressMap) Descriptor() c.ViewDescriptor {
	d := m.desc
	d.Parents = slices.Clone(d.Parents)
	return d
}

// Walk yields a logical-to-member projection without reading payloads.
// A physically bad sector can still occur within a mapped run. Use Read
// for the actual bytes, missing spans, and underlying source provenance.
func (m *AddressMap) Walk(ctx context.Context, w c.Span, emit func(c.Run) error) error {
	if emit == nil || !m.desc.Read.Contains(w) {
		return c.ErrRange
	}
	i := sort.Search(len(m.sections), func(i int) bool { return m.sections[i].Logical.End() > w.Offset })
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		s := m.sections[i]
		relative := at - s.Logical.Offset
		n := min(w.End(), s.Logical.End()) - at
		col := s.Columns[0]
		if len(s.Columns) > 1 {
			u, width := s.Unit, int64(len(s.Columns))
			q, rem := relative/u, relative%u
			n = min(n, u-rem)
			col = s.Columns[q%width]
			relative = (q/width)*u + rem
		}
		r := c.Run{Span: c.Span{Offset: at, Length: n}, Member: col.Member, State: col.State, Reason: col.Reason}
		if col.State == c.Data {
			if m.inputs[col.Member].View == nil {
				r.State, r.Reason, r.Member = c.Missing, "missing member "+col.Member, ""
			} else {
				r.Physical = col.Physical + relative
			}
		}
		if err := emit(r); err != nil {
			return err
		}
		at += n
		if at == s.Logical.End() {
			i++
		}
	}
	return nil
}

func (m *AddressMap) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	if emit == nil {
		return c.ErrRange
	}
	return m.Walk(ctx, w, func(r c.Run) error {
		if r.State == c.Data {
			if Tracing(ctx) {
				return MappedRead(ctx, m.inputs[r.Member].View, c.Mapping{View: m.desc.ID, Kind: "section", Logical: r.Offset, Parent: r.Member, Address: r.Physical}, r.Length, emit)
			}
			return forward(ctx, m.inputs[r.Member].View, c.Span{Offset: r.Physical, Length: r.Length}, r.Offset, emit)
		}
		if Tracing(ctx) {
			return MappedVirtual(ctx, c.Mapping{View: m.desc.ID, Kind: "section", Logical: r.Offset}, r.Length, r.State, r.Reason, emit)
		}
		return virtual(ctx, r.Span, r.State, r.Reason, emit)
	})
}

// forward rebases one contiguous request and rejects malformed parent
// callbacks. Rebuilding is reserved for views that provide real evidence.
func forward(ctx context.Context, parent View, src c.Span, dst int64, emit func(Piece) error) error {
	if !src.Valid() || dst < 0 || dst > math.MaxInt64-src.Length || parent == nil {
		return c.ErrRange
	}
	next := src.Offset
	var failed error
	err := parent.Read(ctx, src, func(p Piece) error {
		if failed != nil {
			return failed
		}
		if failed = ctx.Err(); failed != nil {
			return failed
		}
		if p.Offset != next || !src.Contains(p.Span) || !ValidMapping(p.Mapping, p.Length) {
			failed = c.ErrCorrupt
			return failed
		}
		switch p.State {
		case c.Missing, c.Unreadable, c.AssumedZero:
			if len(p.Bytes) != 0 {
				failed = c.ErrCorrupt
			}
		case c.Data, c.Zero, c.Inferred, c.Rebuilt, c.Decoded:
			if int64(len(p.Bytes)) != p.Length || p.State == c.Decoded && !Decoded(p.Extent) {
				failed = c.ErrCorrupt
			}
		default:
			failed = c.ErrCorrupt
		}
		if failed != nil {
			return failed
		}
		next = p.End()
		p.Offset = dst + (p.Offset - src.Offset)
		failed = emit(p)
		return failed
	})
	if failed != nil {
		return failed
	}
	if err != nil {
		return err
	}
	if next != src.End() {
		return c.ErrCorrupt
	}
	return nil
}

func virtual(ctx context.Context, w c.Span, state c.State, reason string, emit func(Piece) error) error {
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		n := min(w.End()-at, 64<<10)
		p := Piece{Extent: c.Extent{Span: c.Span{Offset: at, Length: n}, State: state, Reason: reason}}
		if state == c.Zero {
			p.Bytes = make([]byte, n)
		}
		if err := emit(p); err != nil {
			return err
		}
		at += n
	}
	return nil
}
