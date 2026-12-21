package fsdriver

import (
	"cmp"
	"context"
	"hash/crc32"
	"math/bits"
	"slices"
	"sort"
)

// CRC32End is an observed checksum and the exclusive end of its checked
// bytes. It does not include any trailing unchecked checksum field.
type CRC32End struct {
	End      int64
	Expected uint32
}

// CRC32Matches reports all matching checked ends up to the first gap.
// Callers decide whether later unevaluable endings remain candidates.
type CRC32Matches struct {
	Ends     []int64
	FirstGap *Span
}

// CRC32Index is immutable, local to one view and polynomial. It holds
// prefix states at selected positions, not file content or authorizations.
type CRC32Index struct {
	shift         *shifts
	horizon       int64
	windows, gaps []Span
	points        map[int64]uint32
	tails         map[uint32][]int64
}

const maxCRCPoints = 1 << 20

type linear [32]uint32
type shifts [63]linear

func (m *linear) apply(x uint32) uint32 {
	var y uint32
	for x != 0 {
		y ^= m[bits.TrailingZeros32(x)]
		x &= x - 1
	}
	return y
}

// Standard CRC concatenation (as in zlib crc32_combine). Construct the
// linear part of a one-byte update from Go's own polynomial table. Squaring
// yields operators for 2, 4, ... bytes, with no zero buffer allocation.
func makeShifts(poly uint32) *shifts {
	tab := crc32.MakeTable(poly)
	var m shifts
	for i := range 32 {
		x := uint32(1) << i
		m[0][i] = tab[byte(x)] ^ (x >> 8)
	}
	for i := 1; i < len(m); i++ {
		for j, x := range m[i-1] {
			m[i][j] = m[i-1].apply(x)
		}
	}
	return &m
}

var ieee = makeShifts(crc32.IEEE)
var castagnoli = makeShifts(crc32.Castagnoli)

func (s *shifts) advance(x uint32, n int64) uint32 {
	for n > 0 {
		x = s[bits.TrailingZeros64(uint64(n))].apply(x)
		n &= n - 1
	}
	return x
}

// IndexCRC32 reads only the union of windows, once per logical byte, using
// the supplied View and its normal meter. Supported polynomials are
// crc32.IEEE and crc32.Castagnoli. All offsets are in view coordinates.
// Endpoints of windows and checks become query positions. Checks must
// have strictly increasing ends and must lie in the union. The index
// retains no reference to the view, the caller's slices or their buffers.
func IndexCRC32(ctx context.Context, v View, poly uint32, windows []Span, checks []CRC32End) (*CRC32Index, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v == nil || len(windows) == 0 {
		return nil, ErrRange
	}
	if len(windows) > maxCRCPoints/2 || len(checks) > maxCRCPoints-2*len(windows) {
		return nil, ErrBudget
	}
	idx := &CRC32Index{}
	switch poly {
	case crc32.IEEE:
		idx.shift = ieee
	case crc32.Castagnoli:
		idx.shift = castagnoli
	default:
		return nil, ErrRange
	}
	tab := crc32.MakeTable(poly)
	bound := v.Descriptor().Read
	if !bound.Valid() {
		return nil, ErrRange
	}
	spans := slices.Clone(windows)
	for _, w := range spans {
		if !bound.Contains(w) {
			return nil, ErrRange
		}
	}
	slices.SortFunc(spans, func(a, b Span) int { return cmp.Compare(a.Offset, b.Offset) })
	points := make([]int64, 0, 2*len(spans)+len(checks))
	for _, w := range spans {
		points = append(points, w.Offset, w.End())
		if n := len(idx.windows); n > 0 && w.Offset <= idx.windows[n-1].End() {
			last := &idx.windows[n-1]
			last.Length = max(last.End(), w.End()) - last.Offset
		} else {
			idx.windows = append(idx.windows, w)
		}
	}
	idx.horizon = idx.windows[len(idx.windows)-1].End()
	for i, item := range checks {
		if i > 0 && checks[i-1].End >= item.End || item.End < 1 || !idx.includes(Span{Offset: item.End - 1, Length: 1}) {
			return nil, ErrRange
		}
		points = append(points, item.End)
	}
	slices.Sort(points)
	points = slices.Compact(points)
	idx.points = make(map[int64]uint32, len(points))
	for _, w := range idx.windows {
		at := w.Offset
		var crc uint32
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		e := v.Read(ctx, w, func(p Piece) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			if p.Offset != at || !w.Contains(p.Span) {
				return ErrCorrupt
			}
			missing := len(p.Bytes) == 0
			if !missing && (int64(len(p.Bytes)) != p.Length || p.State == Missing || p.State == Unreadable) {
				return ErrCorrupt
			}
			if missing {
				n := len(idx.gaps)
				if n > 0 && idx.gaps[n-1].End() == at {
					idx.gaps[n-1].Length += p.Length
				} else {
					if n >= maxCRCPoints {
						return ErrBudget
					}
					idx.gaps = append(idx.gaps, p.Span)
				}
			}
			advance := func(end int64) {
				if end > at {
					if missing {
						crc = 0
					} else {
						crc = crc32.Update(crc, tab, p.Bytes[at-p.Offset:end-p.Offset])
					}
					at = end
				}
			}
			for len(points) > 0 && points[0] <= p.End() {
				if points[0] < at {
					return ErrCorrupt
				}
				advance(points[0])
				idx.points[at] = crc
				points = points[1:]
			}
			advance(p.End())
			return nil
		})
		if e != nil {
			return nil, e
		}
		if at != w.End() {
			return nil, ErrCorrupt
		}
	}
	if len(points) != 0 {
		return nil, ErrCorrupt
	}
	idx.tails = make(map[uint32][]int64, len(checks))
	for i, item := range checks {
		if i%1024 == 0 {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
		}
		k := idx.key(item.End, item.Expected)
		idx.tails[k] = append(idx.tails[k], item.End)
	}
	return idx, nil
}

func (x *CRC32Index) includes(w Span) bool {
	if x == nil || !w.Valid() {
		return false
	}
	i := sort.Search(len(x.windows), func(i int) bool { return x.windows[i].End() > w.Offset })
	return i < len(x.windows) && x.windows[i].Contains(w)
}

func (x *CRC32Index) gap(w Span) *Span {
	i := sort.Search(len(x.gaps), func(i int) bool { return x.gaps[i].End() > w.Offset })
	if i == len(x.gaps) || x.gaps[i].Offset >= w.End() {
		return nil
	}
	g := x.gaps[i]
	at := max(w.Offset, g.Offset)
	return &Span{Offset: at, Length: min(g.End(), w.End()) - at}
}

// Sum has the same result as crc32.Update(previous, table, bytes) for
// the selected range. Both boundaries must be indexed. An unavailable
// part always yields ErrGap, even if current bytes beyond it are readable.
func (x *CRC32Index) Sum(w Span, previous uint32) (uint32, error) {
	if !x.includes(w) {
		return 0, ErrRange
	}
	left, ok := x.points[w.Offset]
	right, known := x.points[w.End()]
	if !ok || !known {
		return 0, ErrRange
	}
	if x.gap(w) != nil {
		return 0, ErrGap
	}
	return right ^ x.shift.advance(left^previous, w.Length), nil
}

// Normalize prefix contributions to the same exclusive position. An
// observed tail and a start share a key exactly when their range checksum
// agrees. Queries never match across gaps or disjoint windows.
func (x *CRC32Index) key(at int64, value uint32) uint32 {
	return x.shift.advance(x.points[at]^value, x.horizon-at)
}

// Matches returns ordered ends in [minimumEnd,w.End()] for bytes starting
// at w.Offset. The start must be indexed. All checks use the same previous
// value as Sum. Exceeding limit yields ErrBudget with no partial answer.
func (x *CRC32Index) Matches(w Span, minimumEnd int64, previous uint32, limit int) (CRC32Matches, error) {
	var r CRC32Matches
	if !x.includes(w) || minimumEnd <= w.Offset || minimumEnd > w.End() || limit < 1 {
		return r, ErrRange
	}
	if _, ok := x.points[w.Offset]; !ok {
		return r, ErrRange
	}
	r.FirstGap = x.gap(w)
	last := w.End()
	if r.FirstGap != nil {
		last = r.FirstGap.Offset
	}
	if last < minimumEnd {
		return r, nil
	}
	ends := x.tails[x.key(w.Offset, previous)]
	lo, _ := slices.BinarySearch(ends, minimumEnd)
	hi := sort.Search(len(ends), func(i int) bool { return ends[i] > last })
	if hi-lo > limit {
		return CRC32Matches{}, ErrBudget
	}
	r.Ends = slices.Clone(ends[lo:hi])
	return r, nil
}
