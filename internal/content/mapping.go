package content

import (
	"context"

	c "github.com/zorrozou/dre/internal/contracts"
)

func ValidMapping(m *c.Mapping, n int64) bool {
	depth := 0
	for ; m != nil; m = m.Next {
		depth++
		if depth > 32 || m.View == "" || m.Kind == "" || !(c.Span{Offset: m.Logical, Length: n}).Valid() || m.Parent != "" && !(c.Span{Offset: m.Address, Length: n}).Valid() || m.Parent == "" && m.Address != 0 || m.Record < 0 {
			return false
		}
	}
	return true
}

// ShiftMapping returns an independent chain for the suffix of an extent.
// Mapping nodes are only built from bounded graph edges.
func ShiftMapping(head *c.Mapping, n int64) *c.Mapping {
	if head == nil || n == 0 {
		return head
	}
	var root *c.Mapping
	link := &root
	for p := head; p != nil; p = p.Next {
		x := *p
		x.Logical += n
		if x.Parent != "" {
			x.Address += n
		}
		x.Next = nil
		*link = &x
		link = &x.Next
	}
	return root
}

func sameMapping(a, b *c.Mapping, n int64) bool {
	for depth := 0; a != nil && b != nil; depth++ {
		if depth >= 32 {
			return false
		}
		x, y := *a, *b
		x.Logical += n
		if x.Parent != "" {
			x.Address += n
		}
		x.Next, y.Next = nil, nil
		if x != y {
			return false
		}
		a, b = a.Next, b.Next
	}
	return a == nil && b == nil
}

// MappedRead delegates one contiguous range. Parent errors and gaps must
// reach the caller even when another layer could supply plausible bytes.
func MappedRead(ctx context.Context, parent View, m c.Mapping, length int64, emit func(Piece) error) error {
	w := c.Span{Offset: m.Address, Length: length}
	if m.View == "" || m.Kind == "" || m.Parent == "" || m.Next != nil || parent == nil || !parent.Descriptor().Read.Contains(w) {
		return c.ErrRange
	}
	return forward(ctx, parent, w, m.Logical, func(p Piece) error {
		if !ValidMapping(p.Mapping, p.Length) {
			return c.ErrCorrupt
		}
		x := m
		x.Address += p.Offset - m.Logical
		x.Logical = p.Offset
		x.Next = p.Mapping
		p.Mapping = &x
		return emit(p)
	})
}
