package usage

import (
	"context"
	"sort"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// InitialVerifier is an optional, format-specific check for a replacement
// volume which still has verifiable formatter state. It returns no provider
// if the initial state cannot be established. Missing history is NOT proof
// of initialization. The returned map supplies current allocation only and
// is scoped to this authorized volume. Do not call Open on it.
type InitialVerifier interface {
	Historian
	InitialAllocation(context.Context, f.Volume) (Provider, string, error)
}

// InitialMap never proves absence of past writes. Whole-file delivery
// requires independent verification under an explicit expected-file grant.
// A separate provisional projection cannot establish historical freedom.
type InitialMap struct {
	provider        Provider
	spec            f.Spec
	volume, version string
	probe           f.Probe
	proof           string
}

func (a *InitialMap) Probe() f.Probe { return a.probe }
func (a *InitialMap) Reason() string { return a.proof }

// VerifyInitial cannot change a matched current identity or turn a missing
// primary into a previous identity. A narrow provider may support only the
// allocation part of a layout which the ordinary driver cannot enumerate.
func VerifyInitial(ctx context.Context, d Historian, v f.Volume, primary f.Probe) (*InitialMap, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	verifier, ok := d.(InitialVerifier)
	if !ok || !primary.Matched || primary.VolumeID == "" {
		return nil, nil
	}
	p, reason, e := verifier.InitialAllocation(ctx, v)
	if e != nil {
		return nil, e
	}
	if p == nil {
		return nil, nil
	}
	if p.Spec() != d.Spec() || strings.TrimSpace(reason) == "" || !f.ValidText(reason, 1024) {
		return nil, f.ErrCorrupt
	}
	a, e := p.Probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !a.Matched || a.Unsupported != "" || a.BlockSize <= 0 || a.VolumeID != primary.VolumeID ||
		primary.BlockSize > 0 && primary.BlockSize != a.BlockSize || !f.ValidText(a.VolumeID, 256) {
		return nil, f.ErrCorrupt
	}
	return &InitialMap{provider: p, spec: d.Spec(), volume: v.ID(), version: v.Version(), probe: a, proof: reason}, nil
}

// CheckFree evaluates every byte of the old mapping against the initialized
// map. Require confirmed free coverage; one unknown byte is a veto. No
// conclusion about unrecorded writes is made or saved as normal history.
func (a *InitialMap) CheckFree(ctx context.Context, v f.Volume, q Query, in PriorFile, limit int) (bool, error) {
	if e := ctx.Err(); e != nil {
		return false, e
	}
	if a == nil || a.provider == nil || v.ID() != a.volume || v.Version() != a.version {
		return false, f.ErrRange
	}
	prior, span, e := NormalizePrior(in)
	if e != nil {
		return false, e
	}
	if span != q.Span || canonicalVolume(prior.Key.Volume) == canonicalVolume(a.probe.VolumeID) {
		return false, f.ErrRange
	}
	var cursor int64
	for _, r := range prior.Extents {
		if cursor != r.Offset {
			return false, f.ErrRange
		}
		cursor = r.End()
	}
	if cursor != prior.Size {
		return false, f.ErrRange
	}
	report, e := Inspect(ctx, a.provider, v, q, false, limit)
	if e != nil {
		return false, e
	}
	if report.Probe != a.probe || report.Driver != a.spec || a.provider.Spec() != a.spec {
		return false, f.ErrCorrupt
	}
	// Merge adjacent authenticated free segments, then compare each old
	// extent once. Intervening bytes outside the mapping need not be free.
	var free []f.Span
	for _, s := range report.Segments {
		if s.Allocation != Free || s.Unconfirmed || len(s.References) == 0 {
			continue
		}
		if n := len(free); n > 0 && free[n-1].End() == s.Offset {
			free[n-1].Length += s.Length
		} else {
			free = append(free, s.Span)
		}
	}
	for _, r := range prior.Extents {
		if e := ctx.Err(); e != nil {
			return false, e
		}
		i := sort.Search(len(free), func(i int) bool { return free[i].End() > r.Physical })
		if i >= len(free) || !free[i].Contains(f.Span{Offset: r.Physical, Length: r.Length}) {
			return false, nil
		}
	}
	return true, nil
}

// InitialFree means currently free in a corroborated initial layout, but
// retained history is unknown. It counts towards Unknown, never
// VerifyContent. A consumer must not treat this as a normal free range.
const InitialFree = "initial_free"

// Provisional marks available intervals of a known former object for
// partial review only. Unlike PreparePrior it never confirms history.
func (a *InitialMap) Provisional(ctx context.Context, v f.Volume, q Query, old string, limit int) (*PriorMap, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a == nil || a.provider == nil || v.ID() != a.volume || v.Version() != a.version || canonicalVolume(old) == "" || strings.TrimSpace(old) != old || !f.ValidText(old, 256) || canonicalVolume(old) == canonicalVolume(a.probe.VolumeID) {
		return nil, f.ErrRange
	}
	r, e := Inspect(ctx, a.provider, v, q, false, limit)
	if e != nil {
		return nil, e
	}
	if r.Probe != a.probe || r.Driver != a.spec || a.provider.Spec() != a.spec || r.History {
		return nil, f.ErrCorrupt
	}
	classes := make([]string, len(r.Segments))
	for i, s := range r.Segments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		classes[i] = Unresolved
		if s.Unconfirmed || len(s.References) == 0 {
			continue
		}
		switch s.Allocation {
		case Free:
			classes[i] = InitialFree
		case Used, Reserved, Shared:
			classes[i] = CurrentUse
		}
	}
	return &PriorMap{report: r, kinds: classes, old: old, volume: a.volume, version: a.version}, nil
}
