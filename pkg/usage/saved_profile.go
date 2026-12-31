package usage

import (
	"context"
	"encoding/hex"
	"reflect"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// SavedProfile describes current space in a trusted, completed inspection.
// It checks internal consistency without access to any underlying view.
// bins must equal the planned count. Zero requests one summary of a
// detailed report, after replaying its saved observations. History and
// comparisons with an earlier file are never eligible.
func SavedProfile(ctx context.Context, a Report, bins, limit int) (Profile, error) {
	if err := ctx.Err(); err != nil {
		return Profile{}, err
	}
	if !a.Span.Valid() || a.Member == "" || a.Version == "" || a.History || a.Prior != nil || limit < 1 || limit > 1<<20 || bins < 0 || bins > 256 || bins > limit {
		return Profile{}, f.ErrRange
	}
	p := a.Probe
	if p.Matched && p.VolumeID == "" || p.BlockSize < 0 || !f.ValidText(p.VolumeID, 1024) || !f.ValidText(p.Reason, 2048) || !f.ValidText(p.Unsupported, 2048) {
		return Profile{}, f.ErrCorrupt
	}
	status := "completed"
	switch {
	case !p.Matched:
		status = "not_matched"
	case p.Unsupported != "":
		status = "unsupported"
	case a.Unknown > 0 || a.Conflict > 0:
		status = "partial"
	}
	if a.Status != status && !(a.Status == "partial" && status == "completed" && (bins == 0 || a.Occupied > 0)) {
		return Profile{}, f.ErrCorrupt
	}
	if bins == 0 {
		return replayCurrent(ctx, a, limit)
	}
	if a.Profile == nil || len(a.Profile.Bins) != bins || a.Evidence != nil || a.Segments != nil {
		return Profile{}, f.ErrCorrupt
	}
	if err := checkBuckets(ctx, a); err != nil {
		return Profile{}, err
	}
	profile := *a.Profile
	profile.Bins = slices.Clone(profile.Bins)
	if profile.LargestFree != nil {
		w := *profile.LargestFree
		profile.LargestFree = &w
	}
	return profile, nil
}

func replayCurrent(ctx context.Context, a Report, limit int) (Profile, error) {
	if a.Profile != nil || len(a.Evidence) > limit {
		return Profile{}, f.ErrCorrupt
	}
	expected := Report{Driver: a.Driver, Member: a.Member, Version: a.Version, Probe: a.Probe, Span: a.Span, Status: "completed"}
	if !a.Probe.Matched || a.Probe.Unsupported != "" {
		expected.Unknown = a.Length
		expected.Status = a.Status
		expected.Segments = []Segment{{Span: a.Span, Allocation: Unknown}}
	} else {
		d := f.Descriptor{ID: a.Member, Version: a.Version, Read: a.Span}
		for _, v := range a.Evidence {
			if v.Kind == Written || v.Kind == Claimed || v.Kind == Released || v.Kind == HistoryGap {
				return Profile{}, f.ErrCorrupt
			}
		}
		idx, e := New(d, a.Evidence)
		if e != nil {
			return Profile{}, f.ErrCorrupt
		}
		expected, e = assessReport(ctx, expected, idx, d)
		if e != nil {
			return Profile{}, e
		}
	}
	if !reflect.DeepEqual(expected, a) {
		return Profile{}, f.ErrCorrupt
	}
	x, e := newTally(a.Span, 1)
	if e != nil {
		return Profile{}, e
	}
	if e = x.reduce(ctx, a); e != nil {
		return Profile{}, e
	}
	if e = x.finish(&a); e != nil {
		return Profile{}, e
	}
	if e = ctx.Err(); e != nil {
		return Profile{}, e
	}
	return *a.Profile, nil
}

// Consume a fixed remaining byte count. Never add untrusted byte counts
// together until their sum is known to fit.
func fills(n int64, parts ...int64) bool {
	for _, v := range parts {
		if v < 0 || v > n {
			return false
		}
		n -= v
	}
	return n == 0
}

func checkBuckets(ctx context.Context, a Report) error {
	p := a.Profile
	n := len(p.Bins)
	x, e := newTally(a.Span, n)
	if e != nil {
		return e
	}
	if p.Observations < 0 || p.Observations > 1<<24 || len(p.EvidenceSHA256) != 64 || p.EvidenceSHA256 != strings.ToLower(p.EvidenceSHA256) {
		return f.ErrCorrupt
	}
	if _, e = hex.DecodeString(p.EvidenceSHA256); e != nil {
		return f.ErrCorrupt
	}
	empty := hex.EncodeToString(x.sum.Sum(nil))
	if (p.Observations == 0) != (p.EvidenceSHA256 == empty) || p.Observations == 0 && a.Unknown != a.Length || (!a.Probe.Matched || a.Probe.Unsupported != "") && p.Observations != 0 {
		return f.ErrCorrupt
	}
	var free, used, unknown, conflict int64
	for i, b := range p.Bins {
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.Span != x.profile.Bins[i].Span || !fills(b.Length, b.Free, b.Occupied, b.Unknown, b.Conflict) || b.Reserved < 0 || b.Reserved > b.Occupied || b.Shared < 0 || b.Shared > b.Occupied-b.Reserved {
			return f.ErrCorrupt
		}
		free += b.Free
		used += b.Occupied
		unknown += b.Unknown
		conflict += b.Conflict
	}
	if free != a.Free || used != a.Occupied || unknown != a.Unknown || conflict != a.Conflict {
		return f.ErrCorrupt
	}
	return checkLongest(a)
}

// A profile discards exact positions. Check what is still provable from
// its counts, including mandatory separators between disjoint free runs.
func checkLongest(a Report) error {
	p := a.Profile
	w := p.LargestFree
	runs := int64(p.FreeRuns)
	if a.Free == 0 {
		if runs != 0 || w != nil {
			return f.ErrCorrupt
		}
		return nil
	}
	if w == nil || !a.Contains(*w) || runs < 1 || runs > a.Free || runs-1 > a.Length-a.Free || w.Length > a.Free-(runs-1) || w.Length < 1+(a.Free-1)/runs {
		return f.ErrCorrupt
	}
	var full int64
	for _, b := range p.Bins {
		inside := max(int64(0), min(w.End(), b.End())-max(w.Offset, b.Offset))
		// Adjacent bytes inside the query must be non-free, otherwise
		// the reported longest run could be extended by at least one.
		var separators int64
		if w.Offset > b.Offset && w.Offset <= b.End() {
			separators++
		}
		if w.End() >= b.Offset && w.End() < b.End() {
			separators++
		}
		if b.Free < inside || b.Length-b.Free < separators {
			return f.ErrCorrupt
		}
		if b.Free == b.Length {
			full += b.Length
			if full > w.Length || full == w.Length && b.End() <= w.Offset {
				return f.ErrCorrupt
			}
		} else {
			full = 0
		}
	}
	return nil
}
