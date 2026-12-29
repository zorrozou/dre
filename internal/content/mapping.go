package content

import (
	"context"
	"strings"
	"unicode/utf8"

	c "github.com/zorrozou/dre/internal/contracts"
)

func ValidMapping(m *c.Mapping, n int64) bool {
	depth := 0
	for ; m != nil; m = m.Next {
		depth++
		switch m.Condition {
		case "", "unchecked":
			if m.Observation != "" {
				return false
			}
		case "verified", "corrected", "uncorrectable", "bad":
			if m.Observation == "" || len(m.Observation) > 256 || !utf8.ValidString(m.Observation) || strings.ContainsRune(m.Observation, 0) {
				return false
			}
		default:
			return false
		}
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
	root := ownMapping(head)
	advanceMapping(root, n)
	return root
}

// Only modify a bounded chain owned by the caller.
func advanceMapping(m *c.Mapping, n int64) {
	for ; m != nil; m = m.Next {
		m.Logical += n
		if m.Parent != "" {
			m.Address += n
		}
	}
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
	if !ValidMapping(&m, length) || m.Parent == "" || m.Next != nil || parent == nil || !parent.Descriptor().Read.Contains(w) {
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

// MappedVirtual reports a range whose mapping establishes an explicit
// logical zero or an isolated gap. No source bytes are fabricated for gaps.
func MappedVirtual(ctx context.Context, m c.Mapping, n int64, state c.State, why string, emit func(Piece) error) error {
	if emit == nil || m.Next != nil || why == "" || !ValidMapping(&m, n) || state != c.Missing && state != c.Unreadable && state != c.Zero && state != c.AssumedZero || (state == c.Zero || state == c.AssumedZero) && m.Parent != "" {
		return c.ErrRange
	}
	return virtual(ctx, c.Span{Offset: m.Logical, Length: n}, state, why, func(p Piece) error {
		x := m
		if x.Parent != "" {
			x.Address += p.Offset - x.Logical
		}
		x.Logical = p.Offset
		p.Mapping = &x
		return emit(p)
	})
}

// HistoricalGap applies only when a file run expects stored data. A
// filesystem-proven sparse run has no parent, and bypasses this check.
const HistoricalGap = "current storage fallback cannot establish historical file bytes"

func currentOnly(x c.Extent) bool {
	if x.State == c.Zero {
		return true
	}
	if x.State != c.Data && x.State != c.Rebuilt && x.State != c.Inferred {
		return false
	}
	if currentMapping(x.Mapping) {
		return true
	}
	if x.Derivation != nil {
		for _, piece := range x.Derivation.Inputs {
			if piece.State == c.Zero || piece.State == c.Data && currentMapping(piece.Mapping) {
				return true
			}
		}
	}
	return false
}
func currentMapping(m *c.Mapping) bool {
	for depth := 0; m != nil; m = m.Next {
		depth++
		if depth > 32 || m.CurrentOnly {
			return true
		}
	}
	return false
}
