package usage

import (
	"context"
	"sort"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// PaddingProvider optionally identifies a reserved alignment gap outside
// active tables and allocatable data. It is not a statement that the
// interval is free. A zero span means that no gap could be established.
type PaddingProvider interface {
	Historian
	AlignmentPadding(context.Context, f.Volume, f.Probe, string) (f.Span, error)
}

// PriorMap holds the immutable result of one current allocation and
// retained-history scan. It can project many earlier file mappings from
// one named old volume onto this member without reopening either driver.
// VerifyContent means "no recorded conflict", never "original bytes".
type PriorMap struct {
	report               Report
	padding              f.Span
	kinds                []string
	old, volume, version string
}

func PreparePrior(ctx context.Context, d Historian, v f.Volume, q Query, old string, limit int) (*PriorMap, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if canonicalVolume(old) == "" || !f.ValidText(old, 256) || strings.TrimSpace(old) != old {
		return nil, f.ErrRange
	}
	a, e := Inspect(ctx, d, v, q, true, limit)
	if e != nil {
		return nil, e
	}
	if !a.Probe.Matched || a.Probe.Unsupported != "" || canonicalVolume(a.Probe.VolumeID) == "" || canonicalVolume(a.Probe.VolumeID) == canonicalVolume(old) {
		return nil, f.ErrCorrupt
	}
	kinds, e := dispositions(ctx, a, old)
	if e != nil {
		return nil, e
	}
	var padding f.Span
	if provider, ok := d.(PaddingProvider); ok {
		padding, e = provider.AlignmentPadding(ctx, v, a.Probe, q.Member)
		if e != nil {
			return nil, e
		}
		slot, exists := v.Member(q.Member)
		if !exists || padding != (f.Span{}) && (!padding.Valid() || !slot.View.Descriptor().Read.Contains(padding)) {
			return nil, f.ErrCorrupt
		}
	}
	return &PriorMap{report: a, padding: padding, kinds: kinds, old: old, volume: v.ID(), version: v.Version()}, nil
}

func (m *PriorMap) Probe() f.Probe { return m.report.Probe }

// Assess binds the old identity, member, version and scan interval. Each
// result owns its segment array. Gaps in the file map remain unknown.
func (m *PriorMap) Assess(ctx context.Context, v f.Volume, member string, in PriorFile) (*PriorAssessment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slot, ok := v.Member(member)
	if m == nil || !ok || m.volume != v.ID() || m.version != v.Version() || member != m.report.Member || slot.Version != m.report.Version || m.old != in.Key.Volume {
		return nil, f.ErrRange
	}
	file, span, e := NormalizePrior(in)
	if e != nil || !m.report.Span.Contains(span) {
		return nil, f.ErrRange
	}
	return projectKnown(ctx, m.report, m.kinds, file)
}

// ReservedPadding is deliberately narrower than VerifyContent. Callers
// may interpret a full checksummed former metadata record inside this gap,
// never arbitrary old data blocks. Require complete reserved coverage and
// no other evidence for the entire record, not only the inline payload.
func (m *PriorMap) ReservedPadding(w f.Span) bool {
	if m == nil || !w.Valid() || !m.padding.Contains(w) || !m.report.Span.Contains(w) {
		return false
	}
	pos := w.Offset
	i := sort.Search(len(m.report.Segments), func(i int) bool { return m.report.Segments[i].End() > pos })
	for ; i < len(m.report.Segments) && pos < w.End(); i++ {
		s := m.report.Segments[i]
		if s.Offset > pos || s.Allocation != Reserved || s.Unconfirmed || len(s.References) != 1 {
			return false
		}
		e := m.report.Evidence[s.References[0]]
		if !e.Confirmed || e.Kind != Reserved {
			return false
		}
		pos = s.End()
	}
	return pos >= w.End()
}
