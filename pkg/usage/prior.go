package usage

import (
	"context"
	"sort"
	"strings"
	"unicode"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type PriorFile = c.PriorFile
type PriorExtent = c.PriorExtent
type PriorAssessment = c.PriorAssessment
type PriorSegment = c.PriorSegment

const (
	CurrentUse    = "current_use"
	HistoryUse    = "history_use"
	VerifyContent = "verify_content"
	Unresolved    = "unknown"
	maxPriorParts = 32768
)

func canonicalVolume(id string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", ""))
}

// NormalizePrior takes a private, file-ordered copy and returns the smallest
// member interval covering all physical extents. Logical gaps stay unmapped.
// Only direct mappings with equal logical and physical lengths are supported.
func NormalizePrior(in PriorFile) (PriorFile, f.Span, error) {
	var empty PriorFile
	k := in.Key
	if in.Size <= 0 || len(in.Extents) == 0 || len(in.Extents) > 4096 || canonicalVolume(k.Volume) == "" || k.Object == "" {
		return empty, f.Span{}, f.ErrRange
	}
	for _, s := range []string{k.StorageVersion, k.Volume, k.Tree, k.Snapshot, k.Object, k.Generation, k.Stream} {
		if !f.ValidText(s, 1024) || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.TrimSpace(s) != s {
			return empty, f.Span{}, f.ErrRange
		}
	}
	in.Extents = append([]PriorExtent(nil), in.Extents...)
	sort.Slice(in.Extents, func(i, j int) bool { return in.Extents[i].Offset < in.Extents[j].Offset })
	lo, hi, prev := in.Extents[0].Physical, int64(0), int64(0)
	for _, r := range in.Extents {
		physical := f.Span{Offset: r.Physical, Length: r.Length}
		if !physical.Valid() || !r.Valid() || r.End() > in.Size || r.Offset < prev {
			return empty, f.Span{}, f.ErrRange
		}
		prev = r.End()
		lo = min(lo, r.Physical)
		hi = max(hi, physical.End())
	}
	return in, f.Span{Offset: lo, Length: hi - lo}, nil
}

// InspectPrior compares a caller-supplied pre-format file map to a new
// volume on the same member. The caller establishes the address origin and
// chronology. A positive hit is evidence of use, never proof of a write.
// This operation cannot create a recovery candidate or deliver bytes.
func InspectPrior(ctx context.Context, d Provider, v f.Volume, q Query, in PriorFile, limit int) (Report, error) {
	if e := ctx.Err(); e != nil {
		return Report{}, e
	}
	prior, span, e := NormalizePrior(in)
	if e != nil {
		return Report{}, e
	}
	if q.Span != span {
		return Report{}, f.ErrRange
	}
	r, e := Inspect(ctx, d, v, q, true, limit)
	if e != nil {
		return Report{}, e
	}
	r.Prior, e = project(ctx, r, prior)
	if e != nil {
		return Report{}, e
	}
	if r.Status == "completed" && r.Prior.Status != "completed" {
		r.Status = "partial"
	}
	return r, nil
}

// Compute each disposition once even if thousands of file ranges alias it.
func dispositions(ctx context.Context, a Report, oldVolume string) ([]string, error) {
	next := a.Offset
	id := canonicalVolume(a.Probe.VolumeID)
	distinct := a.History && a.Probe.Matched && a.Probe.Unsupported == "" && id != "" && canonicalVolume(oldVolume) != id
	kinds := make([]string, len(a.Segments))
	for i, s := range a.Segments {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if s.Offset != next || !a.Span.Contains(s.Span) {
			return nil, f.ErrCorrupt
		}
		next = s.End()
		event, missing := false, s.Unconfirmed
		for _, ref := range s.References {
			if ref < 0 || ref >= len(a.Evidence) {
				return nil, f.ErrCorrupt
			}
			ev := a.Evidence[ref]
			if !ev.Contains(s.Span) {
				return nil, f.ErrCorrupt
			}
			missing = missing || !ev.Confirmed
			if ev.Confirmed && (ev.Kind == Written || ev.Kind == Claimed || ev.Kind == Released) {
				event = true
			}
		}
		switch {
		case !distinct, s.Allocation == Conflict:
			kinds[i] = Unresolved
		case s.Allocation == Used || s.Allocation == Shared || s.Allocation == Reserved:
			kinds[i] = CurrentUse
		case event:
			kinds[i] = HistoryUse
		case s.Allocation == Free && !missing:
			kinds[i] = VerifyContent
		default:
			kinds[i] = Unresolved
		}
	}
	if next != a.End() {
		return nil, f.ErrCorrupt
	}
	return kinds, nil
}

func project(ctx context.Context, a Report, in PriorFile) (*PriorAssessment, error) {
	kinds, e := dispositions(ctx, a, in.Key.Volume)
	if e != nil {
		return nil, e
	}
	return projectKnown(ctx, a, kinds, in)
}

func projectKnown(ctx context.Context, a Report, kinds []string, in PriorFile) (*PriorAssessment, error) {
	p := &PriorAssessment{Key: in.Key, Size: in.Size, Status: "completed"}
	pos := int64(0)
	add := func(n, physical int64, index int, kind string) error {
		if n == 0 {
			return nil
		}
		if n < 0 || n > p.Size-pos {
			return f.ErrCorrupt
		}
		if len(p.Segments) >= maxPriorParts {
			return f.ErrBudget
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		switch kind {
		case CurrentUse:
			p.CurrentUse += n
		case HistoryUse:
			p.HistoryUse += n
		case VerifyContent:
			p.VerifyContent += n
		default:
			p.Unknown += n
			p.Status = "partial"
		}
		p.Segments = append(p.Segments, PriorSegment{Span: f.Span{Offset: pos, Length: n}, Physical: physical, Segment: index, Disposition: kind})
		pos += n
		return nil
	}
	for _, ext := range in.Extents {
		if e := add(ext.Offset-pos, -1, -1, Unresolved); e != nil {
			return nil, e
		}
		start, end := ext.Physical, ext.Physical+ext.Length
		idx := sort.Search(len(a.Segments), func(i int) bool { return a.Segments[i].End() > start })
		for start < end {
			if idx >= len(a.Segments) || a.Segments[idx].Offset > start {
				return nil, f.ErrCorrupt
			}
			n := min(end, a.Segments[idx].End()) - start
			if e := add(n, start, idx, kinds[idx]); e != nil {
				return nil, e
			}
			start += n
			idx++
		}
	}
	if e := add(in.Size-pos, -1, -1, Unresolved); e != nil {
		return nil, e
	}
	return p, nil
}
