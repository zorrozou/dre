package fsdriver

import (
	"bytes"
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/content"
)

// PagePlan describes competing page sizes relative to the same historical
// origin. Offset is relative to the page start, or to its end if negative.
type PagePlan struct {
	Sizes   []int64
	Marker  []byte
	Offset  int64
	MaxHits int
}

// PageSurvey counts complete windows; a missing byte invalidates that entire
// window for the corresponding size. A hit is only a literal, not a diagnosis.
type PageSurvey struct {
	Size                    int64
	Readable, Missing, Hits int64
	Trailing                int64
}

// PageCandidate holds the actual interval and a private copy of its bytes.
// Number is relative to the requested span, never the host disk.
type PageCandidate struct {
	Span
	Number int64
	Bytes  []byte
}

// WalkPages reads the union of the requested complete pages once. Results
// arrive in increasing offset and then size order. Page sizes are distinct
// powers of two between 512 and 1 MiB. The caller supplies a shared positive
// hit limit. On failure, earlier callbacks are provisional; never infer a
// unique geometry or publish a recovered file from an incomplete walk.
func WalkPages(ctx context.Context, v View, w Span, plan PagePlan, visit func(PageCandidate) error) ([]PageSurvey, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v == nil || visit == nil || !v.Descriptor().Read.Contains(w) || len(plan.Sizes) < 1 || len(plan.Sizes) > 12 || len(plan.Marker) < 1 || len(plan.Marker) > 256 || plan.MaxHits <= 0 {
		return nil, ErrRange
	}
	sizes := slices.Clone(plan.Sizes)
	slices.Sort(sizes)
	marker := bytes.Clone(plan.Marker)
	results := make([]PageSurvey, len(sizes))
	probes := make([]int64, len(sizes))
	for i, n := range sizes {
		if n < 512 || n > 1<<20 || n&(n-1) != 0 || i > 0 && n == sizes[i-1] {
			return nil, ErrRange
		}
		p := plan.Offset
		if p < 0 {
			p += n
		}
		if p < 0 || p > n-int64(len(marker)) {
			return nil, ErrRange
		}
		probes[i] = p
		results[i] = PageSurvey{Size: n, Trailing: w.Length % n}
	}
	minimum := sizes[0]
	total := w.Length - w.Length%minimum
	buf := make([]byte, min(total, 1<<20))
	// Mark availability at the finest alignment. Every larger page
	// consists of whole cells; a prefix sum avoids repeated gap scans.
	missed := make([]int, len(buf)/int(minimum)+1)
	remaining := plan.MaxHits
	for base := int64(0); base < total; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clear(missed)
		part := Span{Offset: w.Offset + base, Length: min(total-base, int64(len(buf)))}
		at := part.Offset
		e := v.Read(ctx, part, func(p Piece) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if p.Offset != at || !part.Contains(p.Span) {
				return ErrCorrupt
			}
			available, e := content.Observed(p)
			if e != nil {
				return e
			}
			if available {
				copy(buf[at-part.Offset:], p.Bytes)
			} else {
				for k := (at - part.Offset) / minimum; k <= (p.End()-1-part.Offset)/minimum; k++ {
					missed[k+1] = 1
				}
			}
			at = p.End()
			return nil
		})
		if e != nil {
			return nil, e
		}
		if at != part.End() {
			return nil, ErrCorrupt
		}
		for i := 1; i < len(missed); i++ {
			missed[i] += missed[i-1]
		}
		for off := int64(0); off < part.Length; off += minimum {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			for i, n := range sizes {
				if off%n != 0 || n > part.Length-off {
					break
				}
				s := &results[i]
				if missed[off/minimum] != missed[(off+n)/minimum] {
					s.Missing++
					continue
				}
				s.Readable++
				start := off + probes[i]
				if !bytes.Equal(buf[start:start+int64(len(marker))], marker) {
					continue
				}
				if remaining == 0 {
					return nil, ErrBudget
				}
				remaining--
				s.Hits++
				hit := PageCandidate{Span: Span{Offset: part.Offset + off, Length: n}, Number: (base + off) / n, Bytes: bytes.Clone(buf[off : off+n])}
				if e := visit(hit); e != nil {
					return nil, e
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
		}
		base += part.Length
	}
	return results, nil
}
