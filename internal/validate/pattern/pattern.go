// Package pattern evaluates inert user-defined carving rules. A matching
// template establishes a tentative extent only, never an authenticated file.
package pattern

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const Version = "file-rule/1"
const MaxRules = 16

type Pattern struct {
	rule                 c.FileRule
	needle               int
	header, mask, footer []byte
}

func uniformFill(b []byte) bool {
	return bytes.Count(b, []byte{0}) == len(b) || bytes.Count(b, []byte{255}) == len(b)
}

func literal(s string) ([]byte, error) {
	if len(s) < 8 || len(s) > 512 || len(s)%2 != 0 {
		return nil, c.ErrRange
	}
	b, e := hex.DecodeString(s)
	if e != nil || uniformFill(b) {
		return nil, c.ErrRange
	}
	return b, nil
}

// Compile normalizes equivalent representations and freezes the integer
// field independently of its caller. The scan marker is a literal prefix.
func Compile(r c.FileRule) (Pattern, error) {
	if len(r.Name) == 0 || len(r.Name) > 32 || r.Name[0] < 'a' || r.Name[0] > 'z' || strings.Trim(r.Name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" ||
		r.Offset < 0 || r.Offset > 16<<20 || r.Fixed < 0 || r.Min < 0 || r.Max < 0 {
		return Pattern{}, c.ErrRange
	}
	h, err := literal(r.Header)
	if err != nil {
		return Pattern{}, err
	}
	r.Header = hex.EncodeToString(h)
	mask := bytes.Repeat([]byte{255}, len(h))
	if r.Mask != "" {
		if len(r.Mask) != len(r.Header) {
			return Pattern{}, c.ErrRange
		}
		if _, e := hex.Decode(mask, []byte(r.Mask)); e != nil {
			return Pattern{}, c.ErrRange
		}
	}
	prefix := len(h)
	for i, v := range mask {
		if v != 255 && i < prefix {
			prefix = i
		}
		if h[i]&^v != 0 {
			return Pattern{}, c.ErrRange
		}
	}
	if prefix < 4 || uniformFill(h[:prefix]) {
		return Pattern{}, c.ErrRange
	}
	r.Mask = ""
	if prefix < len(h) {
		r.Mask = hex.EncodeToString(mask)
	}
	var f []byte
	if r.Footer != "" {
		f, err = literal(r.Footer)
		if err != nil {
			return Pattern{}, err
		}
		r.Footer = hex.EncodeToString(f)
	}
	needed := r.Offset + int64(len(h))
	if r.Length != nil {
		n := *r.Length
		if n.Offset < 0 || n.Offset > 16<<20 || n.Order != "big" && n.Order != "little" || n.Width != 1 && n.Width != 2 && n.Width != 4 && n.Width != 8 {
			return Pattern{}, c.ErrRange
		}
		// An adjustment is a small header/trailer correction, never an expression.
		if n.Adjust < -(16<<20) || n.Adjust > 16<<20 {
			return Pattern{}, c.ErrRange
		}
		needed = max(needed, n.Offset+int64(n.Width))
		r.Length = &n
	}
	needed += int64(len(f))
	if r.Fixed != 0 {
		if r.Fixed < needed || r.Length != nil || r.Min != 0 || r.Max != 0 {
			return Pattern{}, c.ErrRange
		}
	} else if r.Length == nil && len(f) == 0 || r.Min < needed || r.Max < r.Min {
		return Pattern{}, c.ErrRange
	}
	return Pattern{rule: r, needle: prefix, header: h, mask: mask, footer: f}, nil
}

func (p Pattern) Rule() c.FileRule {
	a := p.rule
	if a.Length != nil {
		l := *a.Length
		a.Length = &l
	}
	return a
}
func (p Pattern) Header() string { return string(p.header[:p.needle]) }
func (p Pattern) ProbeSize() int { return len(p.header) }
func (p Pattern) SearchFooter() string {
	if p.rule.Fixed == 0 && p.rule.Length == nil {
		return string(p.footer)
	}
	return ""
}
func (p Pattern) Accept(b []byte) bool {
	if len(b) != len(p.header) {
		return false
	}
	for i, v := range p.header {
		if b[i]&p.mask[i] != v {
			return false
		}
	}
	return true
}

func read(ctx context.Context, v content.View, at int64, n int) ([]byte, error) {
	w := c.Span{Offset: at, Length: int64(n)}
	if !v.Descriptor().Read.Contains(w) || n > 256 {
		return nil, c.ErrRange
	}
	src, e := content.NewStream(ctx, v, w)
	if e != nil {
		return nil, e
	}
	buf := make([]byte, n)
	if _, e = io.ReadFull(src, buf); e != nil {
		if errors.Is(e, content.ErrGap) {
			return nil, nil
		}
		return nil, e
	}
	return buf, nil
}

func size(b []byte, field *c.RuleLength) (int64, bool) {
	if len(b) != field.Width {
		return 0, false
	}
	var order binary.ByteOrder = binary.BigEndian
	if field.Order == "little" {
		order = binary.LittleEndian
	}
	var n uint64
	switch len(b) {
	case 1:
		n = uint64(b[0])
	case 2:
		n = uint64(order.Uint16(b))
	case 4:
		n = uint64(order.Uint32(b))
	case 8:
		n = order.Uint64(b)
	default:
		return 0, false
	}
	if n > math.MaxInt64 || field.Adjust > 0 && int64(n) > math.MaxInt64-field.Adjust {
		return 0, false
	}
	return int64(n) + field.Adjust, true
}

// Prepare bounds searches by the next instance of this same template.
// The first literal alone cannot define a file. Fixed and encoded lengths
// do not depend on other signatures found inside the proposed record.
func (p Pattern) Prepare(ctx context.Context, v content.View, heads, ends []int64, q c.Request) (validate.Prepared, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v == nil || !v.Descriptor().Read.Valid() || q.MaxRecord < 1 || !slices.IsSorted(heads) || !slices.IsSorted(ends) {
		return nil, c.ErrCorrupt
	}
	return func(ctx context.Context, start int64) ([]validate.Match, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		w := v.Descriptor().Read
		if start < w.Offset || start >= w.End() {
			return nil, c.ErrRange
		}
		r := p.rule
		limit := min(q.MaxRecord, w.End()-start)
		stub := r.Offset + int64(len(p.header))
		if limit < stub {
			return nil, nil
		}
		h, e := read(ctx, v, start+r.Offset, len(p.header))
		if e != nil || !p.Accept(h) {
			return nil, e
		}
		answer := func(n int64, result, reason string) ([]validate.Match, error) {
			return []validate.Match{{Anchor: r.Offset, End: start + n, Codec: "custom-" + r.Name, Result: result, Reason: reason}}, nil
		}
		unknown := func(reason string) ([]validate.Match, error) { return answer(stub, "unbounded", reason) }
		n := r.Fixed
		tail := int64(len(p.footer))
		switch {
		case n != 0:
			if n > limit {
				return unknown("declared size exceeds readable scope or record budget")
			}
		case r.Length != nil:
			l := r.Length
			if l.Offset+int64(l.Width) > limit {
				return unknown("length field outside the selected scope")
			}
			buf, err := read(ctx, v, start+l.Offset, l.Width)
			if err != nil {
				return nil, err
			}
			var ok bool
			n, ok = size(buf, l)
			if !ok || n < r.Min || n > r.Max || n > limit {
				return unknown("unavailable or out-of-range length field")
			}
		default:
			j, _ := slices.BinarySearch(heads, start+1)
			if j < len(heads) {
				limit = min(limit, heads[j]-start)
			}
			limit = min(limit, r.Max)
			if limit < r.Min {
				return unknown("interval shorter than required minimum")
			}
			lo, _ := slices.BinarySearch(ends, start+r.Min-tail)
			hi, _ := slices.BinarySearch(ends, start+limit-tail+1)
			if lo == hi {
				return unknown("no terminator in selected interval")
			}
			if hi-lo != 1 {
				return unknown("multiple possible endings in selected interval")
			}
			n = ends[lo] - start + tail
			// Across a gap an earlier terminator could be invisible.
			stream, err := content.NewStream(ctx, v, c.Span{Offset: start, Length: n})
			if err != nil {
				return nil, err
			}
			if _, err = io.Copy(io.Discard, stream); err != nil {
				if errors.Is(err, content.ErrGap) {
					return unknown("a gap may conceal another ending")
				}
				return nil, err
			}
		}
		if tail > 0 {
			b, err := read(ctx, v, start+n-tail, int(tail))
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(b, p.footer) {
				return unknown("endpoint marker absent or unreadable")
			}
		}
		return answer(n, "prefix", "extent inferred from a user rule only, file identity, type and integrity unverified")
	}, nil
}
