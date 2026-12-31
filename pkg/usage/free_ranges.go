package usage

import (
	"context"
	"encoding/binary"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const runsPerGroup = 256
const maxRangeData = 64 << 20

// FreeRanges is an immutable search index over an already authorized
// data-member interval. Its spans describe current observations only.
// No value from this type authorizes reads, carving or file delivery.
// Each group reserves four bytes per run initially: two common 4 KiB
// deltas fit in two varints. Larger deltas grow just that group's buffer.
type FreeRanges struct {
	stats  FreeRangeStats
	groups []rangeGroup
}

// FreeRangeStats counts current observations and encoded range bytes.
// PackedBytes excludes the in-memory directory and allocator overhead.
// The digest binds the entire observation sequence, including non-free
// areas. It cannot establish the identity of the underlying file data.
type FreeRangeStats struct {
	f.Span
	Observations   int
	FreeRuns       int
	FreeBytes      int64
	OccupiedBytes  int64
	UnknownBytes   int64
	EvidenceSHA256 string
	PackedBytes    int
}

// Groups are independently decodable. A seek can skip earlier groups
// without allocating a slice for every omitted interval.
type rangeGroup struct {
	first, end, before int64
	count              int
	data               []byte
}

func (x *FreeRanges) Stats() FreeRangeStats { return x.stats }

// CollectFreeRanges consumes the complete ordered map before exposing
// even the first run. Unconfirmed, missing and non-free observations
// are not selected. Independent historical claims still apply.
func CollectFreeRanges(ctx context.Context, d PartitionGuard, v f.Volume, prior f.Probe, q Query, limit int) (*FreeRanges, error) {
	return CollectOrderedFreeRanges(ctx, d, v, prior, q, limit)
}

// CollectOrderedFreeRanges accepts an ordered map from an ordinary
// file driver or an exclusion-only guard. The result never authorizes
// delivery. Recheck allocation over each candidate's entire region
// and apply mapping claims before export.
func CollectOrderedFreeRanges(ctx context.Context, d OrderedAllocation, v f.Volume, prior f.Probe, q Query, limit int) (*FreeRanges, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := guardScope(d, v, q, limit); e != nil {
		return nil, e
	}
	p, e := guardProbe(ctx, d, v, prior)
	if e != nil {
		return nil, e
	}
	t, e := newTally(q.Span, 1)
	if e != nil {
		return nil, e
	}
	x := &FreeRanges{stats: FreeRangeStats{Span: q.Span}}
	var pending f.Span
	flush := func() error {
		if pending.Length == 0 {
			return nil
		}
		err := x.add(pending)
		pending = f.Span{}
		return err
	}
	collect := func(r Observation) error {
		t.evidence(r)
		k := r.Kind
		if !r.Confirmed {
			k = Unknown
		}
		if err := t.segment(r.Span, k); err != nil {
			return err
		}
		if k != Free {
			return flush()
		}
		if pending.Length == 0 {
			pending.Offset = r.Offset
		}
		pending.Length += r.Length
		return nil
	}
	if e = walkPartition(ctx, d, v, p, q, limit, collect); e != nil {
		return nil, e
	}
	if e = flush(); e != nil {
		return nil, e
	}
	a := Report{Span: q.Span, Status: "completed"}
	if e = t.finish(&a); e != nil {
		return nil, e
	}
	if a.Conflict != 0 || a.Free != x.stats.FreeBytes || a.Profile.FreeRuns != x.stats.FreeRuns {
		return nil, f.ErrCorrupt
	}
	x.stats.OccupiedBytes = a.Occupied
	x.stats.UnknownBytes = a.Unknown
	x.stats.Observations = a.Profile.Observations
	x.stats.EvidenceSHA256 = a.Profile.EvidenceSHA256
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return x, nil
}

func (x *FreeRanges) add(w f.Span) error {
	if !x.stats.Contains(w) {
		return f.ErrCorrupt
	}
	n := len(x.groups)
	if n > 0 && x.groups[n-1].end >= w.Offset {
		return f.ErrCorrupt
	}
	if n == 0 || x.groups[n-1].count == runsPerGroup {
		x.groups = append(x.groups, rangeGroup{first: w.Offset, end: w.Offset, before: x.stats.FreeBytes, data: make([]byte, 0, 4*runsPerGroup)})
	}
	g := &x.groups[len(x.groups)-1]
	prev := len(g.data)
	g.data = binary.AppendUvarint(g.data, uint64(w.Offset-g.end))
	g.data = binary.AppendUvarint(g.data, uint64(w.Length))
	x.stats.PackedBytes += len(g.data) - prev
	if x.stats.PackedBytes > maxRangeData {
		return f.ErrBudget
	}
	g.end = w.End()
	g.count++
	x.stats.FreeRuns++
	x.stats.FreeBytes += w.Length
	return nil
}

type rangeReader struct {
	last int64
	buf  []byte
}

func (g *rangeGroup) reader() rangeReader { return rangeReader{last: g.first, buf: g.data} }

// The only producer is add, above. These bytes are never deserialized
// from an external file or from a stored checkpoint.
func (r *rangeReader) next() f.Span {
	gap, n := binary.Uvarint(r.buf)
	length, k := binary.Uvarint(r.buf[n:])
	r.buf = r.buf[n+k:]
	out := f.Span{Offset: r.last + int64(gap), Length: int64(length)}
	r.last = out.End()
	return out
}
func (x *FreeRanges) group(pos int64) int {
	return sort.Search(len(x.groups), func(i int) bool { return x.groups[i].end > pos })
}

// Next returns the first confirmed free byte at or after pos, or the
// exclusive end of the query when there is none. Both query endpoints
// are accepted. At most one group needs decoding.
func (x *FreeRanges) Next(pos int64) (int64, error) {
	if x == nil || !x.stats.Valid() || pos < x.stats.Offset || pos > x.stats.End() {
		return 0, f.ErrRange
	}
	i := x.group(pos)
	if i == len(x.groups) {
		return x.stats.End(), nil
	}
	g := &x.groups[i]
	if pos <= g.first {
		return g.first, nil
	}
	it := g.reader()
	for len(it.buf) > 0 {
		w := it.next()
		if w.End() > pos {
			return max(w.Offset, pos), nil
		}
	}
	return 0, f.ErrCorrupt
}

// Before counts confirmed free bytes strictly before the supplied member
// position. Both endpoints of the original query are valid. At most one
// group needs to be decoded, regardless of progress through the member.
func (x *FreeRanges) Before(pos int64) (int64, error) {
	if x == nil || !x.stats.Valid() || pos < x.stats.Offset || pos > x.stats.End() {
		return 0, f.ErrRange
	}
	i := x.group(pos)
	if i == len(x.groups) {
		return x.stats.FreeBytes, nil
	}
	g := &x.groups[i]
	total := g.before
	it := g.reader()
	for len(it.buf) > 0 && it.last < pos {
		s := it.next()
		if s.Offset >= pos {
			break
		}
		total += min(pos, s.End()) - s.Offset
	}
	return total, nil
}

// Walk returns the intersection of each maximal run with w in increasing
// order. The callback receives values and may stop by returning an error.
// Callers may query independent windows concurrently.
func (x *FreeRanges) Walk(ctx context.Context, w f.Span, emit func(f.Span) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if x == nil || !x.stats.Contains(w) || emit == nil {
		return f.ErrRange
	}
	for i := x.group(w.Offset); i < len(x.groups) && x.groups[i].first < w.End(); i++ {
		it := x.groups[i].reader()
		for len(it.buf) > 0 && it.last < w.End() {
			if e := ctx.Err(); e != nil {
				return e
			}
			s := it.next()
			lo, hi := max(w.Offset, s.Offset), min(w.End(), s.End())
			if lo < hi {
				if e := emit(f.Span{Offset: lo, Length: hi - lo}); e != nil {
					return e
				}
			}
		}
	}
	return ctx.Err()
}

func guardScope(d OrderedAllocation, v f.Volume, q Query, limit int) error {
	if d == nil || !d.OrderedCarveAllocation() || limit < 1 || limit > 1<<24 || q.Member != "data" || !q.Valid() {
		return f.ErrRange
	}
	m, ok := v.Member(q.Member)
	if !ok || m.View == nil || !accepts(d, m) || m.Role != "data" {
		return f.ErrRange
	}
	desc := m.View.Descriptor()
	if desc.ID == "" || desc.Version == "" || !desc.Read.Contains(q.Span) {
		return f.ErrRange
	}
	return nil
}
func guardProbe(ctx context.Context, d OrderedAllocation, v f.Volume, prior f.Probe) (f.Probe, error) {
	p, err := d.Probe(ctx, v)
	if err != nil {
		return f.Probe{}, err
	}
	if p != prior || !p.Matched || p.Unsupported != "" || p.VolumeID == "" || p.BlockSize <= 0 || !f.ValidText(p.VolumeID, 1024) || !f.ValidText(p.Reason, 2048) {
		return f.Probe{}, c.ErrIdentity
	}
	return p, ctx.Err()
}
