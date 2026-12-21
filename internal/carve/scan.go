// Package carve discovers candidate markers without requiring a filesystem.
package carve

import (
	"bytes"
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

var header = []byte{0x3f, 0xd7, 0x6c, 0x17}
var footer = []byte{0xc0, 0x28, 0x93, 0xe8}

type Markers struct {
	Headers []int64  `json:"headers,omitempty"`
	Footers []int64  `json:"footers,omitempty"`
	Gaps    []c.Span `json:"gaps,omitempty"`
}

// Batch owns markers by first byte. Its three-byte lookahead never crosses
// the read grant. Carry is discarded across gaps and never persisted.
func Batch(ctx context.Context, v content.View, w c.Span, remaining int) (Markers, error) {
	var m Markers
	bound := v.Descriptor().Read
	if !bound.Contains(w) {
		return m, c.ErrRange
	}
	scan := w
	scan.Length += min(int64(len(header)-1), bound.End()-w.End())
	var tail [3]byte
	size := 0
	err := v.Read(ctx, scan, func(p content.Piece) error {
		if len(p.Bytes) == 0 {
			size = 0
			if p.Offset < w.End() {
				m.Gaps = AddGap(m.Gaps, c.Span{Offset: p.Offset, Length: min(w.End(), p.End()) - p.Offset})
			}
			return nil
		}
		// Inspect only the crossings in this tiny prefix, then the piece itself.
		var seam [6]byte
		n := copy(seam[:], tail[:size])
		n += copy(seam[n:], p.Bytes[:min(3, len(p.Bytes))])
		for i, pattern := range [][]byte{header, footer} {
			dst := &m.Headers
			if i == 1 {
				dst = &m.Footers
			}
			detect := func(b []byte, base int64) error {
				for len(b) >= len(pattern) {
					j := bytes.Index(b, pattern)
					if j < 0 {
						break
					}
					pos := base + int64(j)
					if pos >= w.End() {
						break
					}
					if remaining <= 0 {
						return fmt.Errorf("%w: marker count", c.ErrBudget)
					}
					remaining--
					*dst = append(*dst, pos)
					b = b[j+1:]
					base = pos + 1
				}
				return nil
			}
			if err := detect(seam[:n], p.Offset-int64(size)); err != nil {
				return err
			}
			if err := detect(p.Bytes, p.Offset); err != nil {
				return err
			}
		}
		if len(p.Bytes) >= 3 {
			size = copy(tail[:], p.Bytes[len(p.Bytes)-3:])
		} else {
			size = copy(tail[:], seam[max(0, n-3):n])
		}
		return nil
	})
	if err != nil {
		return Markers{}, err
	}
	return m, nil
}

func AddGap(dst []c.Span, s c.Span) []c.Span {
	if len(dst) > 0 && dst[len(dst)-1].End() == s.Offset {
		dst[len(dst)-1].Length += s.Length
		return dst
	}
	return append(dst, s)
}
