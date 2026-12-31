package usage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Profile = c.AllocationProfile
type Bin = c.AllocationBin

// PartitionInspector opts into a diagnostic-only reduction of a complete,
// strictly ordered current map. No general provider or carving permission
// is inferred from this interface.
type PartitionInspector interface {
	Provider
	OrderedInspection() bool
}

type allocationTally struct {
	profile   Profile
	sum       hash.Hash
	scratch   [1100]byte
	next      int64
	bin       int
	run, best f.Span
}

func newTally(area f.Span, n int) (*allocationTally, error) {
	if !area.Valid() || n < 1 || n > 256 || int64(n) > area.Length {
		return nil, f.ErrRange
	}
	x := &allocationTally{next: area.Offset, sum: sha256.New()}
	x.sum.Write([]byte("dre-allocation-evidence/1\x00"))
	size, extra := area.Length/int64(n), area.Length%int64(n)
	at := area.Offset
	for i := 0; i < n; i++ {
		length := size
		if int64(i) < extra {
			length++
		}
		x.profile.Bins = append(x.profile.Bins, Bin{Span: f.Span{Offset: at, Length: length}})
		at += length
	}
	return x, nil
}

// Fixed byte order and length-prefixed UTF-8 fields let offline tools
// reproduce the digest without serializing the full JSON report.
func (x *allocationTally) evidence(r Observation) {
	b := binary.BigEndian.AppendUint64(x.scratch[:0], uint64(r.Offset))
	b = binary.BigEndian.AppendUint64(b, uint64(r.Length))
	for _, s := range []string{string(r.Kind), r.Source, r.Owner, r.At.Timeline} {
		b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
		b = append(b, s...)
	}
	b = binary.BigEndian.AppendUint64(b, r.At.Order)
	if r.Confirmed {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	x.sum.Write(b)
	x.profile.Observations++
}

func (x *allocationTally) segment(w f.Span, k Kind) error {
	if !w.Valid() || w.Offset != x.next {
		return f.ErrCorrupt
	}
	if k == Free {
		if x.run.Length == 0 {
			x.profile.FreeRuns++
			x.run.Offset = w.Offset
		}
		x.run.Length += w.Length
		if x.run.Length > x.best.Length {
			x.best = x.run
		}
	} else {
		x.run = f.Span{}
	}
	for x.next < w.End() {
		if x.bin >= len(x.profile.Bins) {
			return f.ErrCorrupt
		}
		b := &x.profile.Bins[x.bin]
		step := min(w.End(), b.End()) - x.next
		if step <= 0 {
			return f.ErrCorrupt
		}
		switch k {
		case Free:
			b.Free += step
		case Unknown:
			b.Unknown += step
		case Conflict:
			b.Conflict += step
		case Used, Shared, Reserved:
			b.Occupied += step
			if k == Reserved {
				b.Reserved += step
			}
			if k == Shared {
				b.Shared += step
			}
		default:
			return f.ErrCorrupt
		}
		x.next += step
		if x.next == b.End() {
			x.bin++
		}
	}
	return nil
}
func (x *allocationTally) finish(a *Report) error {
	if x.next != a.End() || x.bin != len(x.profile.Bins) {
		return f.ErrCorrupt
	}
	a.Free, a.Occupied, a.Unknown, a.Conflict = 0, 0, 0, 0
	for _, b := range x.profile.Bins {
		if b.Free+b.Occupied+b.Unknown+b.Conflict != b.Length || b.Reserved+b.Shared > b.Occupied {
			return f.ErrCorrupt
		}
		a.Free += b.Free
		a.Occupied += b.Occupied
		a.Unknown += b.Unknown
		a.Conflict += b.Conflict
	}
	if x.best.Length > 0 {
		w := x.best
		x.profile.LargestFree = &w
	}
	if a.Status == "completed" && (a.Unknown > 0 || a.Conflict > 0) {
		a.Status = "partial"
	}
	x.profile.EvidenceSHA256 = hex.EncodeToString(x.sum.Sum(nil))
	a.Profile = &x.profile
	a.Evidence = nil
	a.Segments = nil
	return nil
}

func (x *allocationTally) reduce(ctx context.Context, a Report) error {
	for _, r := range a.Evidence {
		if e := ctx.Err(); e != nil {
			return e
		}
		x.evidence(r)
	}
	for _, r := range a.Segments {
		if e := ctx.Err(); e != nil {
			return e
		}
		k := r.Allocation
		if k == Free && (r.Unconfirmed || r.Unordered) {
			k = Unknown
		}
		if e := x.segment(r.Span, k); e != nil {
			return e
		}
	}
	return nil
}

// InspectBins reports current allocation only. General providers retain
// all overlap checks and their original record budget. A declared ordered
// inspection validates at most 2^24 observations, retaining at most 256
// bins. Neither path authorizes a file or vouches for old contents.
func InspectBins(ctx context.Context, d Provider, v f.Volume, q Query, bins, limit int) (Report, error) {
	var empty, a Report
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if d == nil || limit < 1 || limit > 1<<20 {
		return empty, f.ErrRange
	}
	if _, blocked := d.(CarveGuard); blocked {
		return empty, f.ErrRange
	}
	x, err := newTally(q.Span, bins)
	if err != nil {
		return empty, err
	}
	if bins > limit {
		return empty, f.ErrBudget
	}
	if order, ok := d.(PartitionInspector); ok && order.OrderedInspection() {
		m, ok := v.Member(q.Member)
		if !ok || m.View == nil || !accepts(d, m) {
			return empty, f.ErrRange
		}
		desc := m.View.Descriptor()
		if desc.ID == "" || desc.Version == "" || !desc.Read.Contains(q.Span) {
			return empty, f.ErrRange
		}
		p, e := d.Probe(ctx, v)
		if e != nil {
			return empty, e
		}
		if p.Matched && p.VolumeID == "" || p.BlockSize < 0 || !f.ValidText(p.VolumeID, 1024) || !f.ValidText(p.Reason, 2048) || !f.ValidText(p.Unsupported, 2048) {
			return empty, f.ErrCorrupt
		}
		a = Report{Member: q.Member, Version: m.Version, Driver: d.Spec(), Probe: p, Span: q.Span, Status: "completed"}
		if !p.Matched || p.Unsupported != "" {
			a.Status = "not_matched"
			if p.Matched {
				a.Status = "unsupported"
			}
			err = x.segment(q.Span, Unknown)
		} else {
			err = walkPartition(ctx, d, v, p, q, 1<<24, func(r Observation) error {
				x.evidence(r)
				k := r.Kind
				if !r.Confirmed {
					k = Unknown
				}
				return x.segment(r.Span, k)
			})
		}
		if err != nil {
			return empty, err
		}
	} else {
		a, err = Inspect(ctx, d, v, q, false, limit)
		if err != nil {
			return empty, err
		}
		if err = x.reduce(ctx, a); err != nil {
			return empty, err
		}
	}
	if err = x.finish(&a); err != nil {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	return a, nil
}
