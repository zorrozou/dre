package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// Volume rebases a granted partition or subregion to zero for the filesystem.
// The parent still emits absolute physical addresses in the evidence.
func Volume(view content.View) (f.Volume, error) {
	d := view.Descriptor()
	v, e := f.Slice(view, "data", d.Read)
	if e != nil {
		return f.Volume{}, e
	}
	members := []f.Member{{ID: "data", Role: "data", Version: d.Version, Size: d.Read.Length, View: v}}
	for _, port := range graph.Companions(view) {
		desc := port.Input.Descriptor()
		m := f.Member{ID: port.ID, Role: port.Role, Version: desc.Version, Size: desc.Read.Length}
		if desc.Kind != "missing" {
			m.View = port.Input
		}
		members = append(members, m)
	}
	return f.NewVolume(d.ID, d.Version, members)
}

func SafePath(path string) bool {
	return fs.ValidPath(path) && path != "." && !strings.ContainsAny(path, "\\:\x00") && len(path) <= 4096
}

// Confirmed tests the link alone. The object must independently qualify
// for delivery. Virtual directories, estimates and hidden links grant nothing.
func Confirmed(link f.Link) bool {
	return link.Change == (f.NameChange{}) && link.Original == (names.Original{}) && link.Proven && link.Reason != "" && SafePath(link.Path) && (link.Visibility == f.Visible || link.Visibility == f.Deleted)
}

// Allowed evaluates links only in the selected object version. An unknown
// ancestor or a hidden lower-layer name has no directory delivery authority.
func Allowed(q c.Request, obj c.Object) bool {
	if t := q.ExpectedFile; t != nil && (!t.Matches(obj) || HasAssumedZero(obj)) {
		return false
	}
	if q.ListOnly || obj.RequireDigest && len(q.MatchSHA256) == 0 || HasAssumedZero(obj) && !acceptsGap(q, obj) {
		return false
	}
	if obj.RequirePartial && (!q.AllowPartial || q.Directory != "" || len(q.MatchSHA256) != 0 || q.ExpectedFile != nil) {
		return false
	}
	if obj.Fragment != nil && (!q.AllowPartial || q.Directory != "") {
		return false
	}
	if obj.Unresolved != "" {
		return false
	}
	if obj.Status == f.Live && !q.IncludeLive {
		return false
	}
	if obj.Status != f.Live && obj.Status != f.Deleted && obj.Status != f.Historical {
		return false
	}
	if q.Directory == "" {
		return true
	}
	for _, link := range obj.Links {
		if Confirmed(link) && strings.HasPrefix(link.Path, q.Directory+"/") {
			return true
		}
	}
	return false
}
func FileID(driver string, key c.FileKey) string {
	b, _ := json.Marshal(key)
	id := sha256.Sum256(b)
	return driver + "-" + hex.EncodeToString(id[:])
}
func validateObject(obj c.Object, probe c.Probe) error {
	if obj.RequirePartial && (obj.Size <= 0 || obj.Status != f.Historical || obj.Fragment != nil || obj.RequireDigest || HasAssumedZero(obj) || len(obj.Links) != 0) {
		return c.ErrCorrupt
	}
	if e := f.ValidateFragment(obj); e != nil {
		return e
	}
	if !f.ValidText(obj.Unresolved, 2048) || obj.Key.Volume == "" || obj.Key.Volume != probe.VolumeID || obj.Key.Object == "" || obj.Size < 0 || len(obj.Runs) > 32768 || len(obj.Links) > 1024 || len(obj.Evidence) > 256 {
		return c.ErrCorrupt
	}
	if obj.Status != f.Live && obj.Status != f.Historical && obj.Status != f.Deleted {
		return c.ErrCorrupt
	}
	for _, s := range []string{obj.Key.StorageVersion, obj.Key.Object, obj.Key.Volume, obj.Key.Stream, obj.Key.Generation, obj.Key.Snapshot, obj.Key.Tree, obj.DataLayer, obj.MetadataLayer} {
		if !f.ValidText(s, 1024) {
			return c.ErrCorrupt
		}
	}
	if (obj.Size == 0) != (len(obj.Runs) == 0) {
		return c.ErrCorrupt
	}
	for _, link := range obj.Links {
		if !SafePath(link.Path) || !link.Original.Matches(link.Path) || link.Proven && link.Original != (names.Original{}) || !f.ValidText(link.Reason, 2048) || !f.ValidText(link.Parent, 1024) || !f.ValidText(link.Layer, 1024) || link.Proven && link.Reason == "" {
			return c.ErrCorrupt
		}
		if h := link.Change; h != (f.NameChange{}) {
			if link.Proven || link.Visibility != f.Deleted || link.Parent == "" || link.Reason == "" ||
				obj.Status == f.Live || h.Timeline == "" || !f.ValidText(h.Timeline, 128) || h.Observed == 0 || h.Changed <= h.Observed {
				return c.ErrCorrupt
			}
			switch h.Kind {
			case f.AliasRemoved, f.NameReassigned, f.LastUnlink:
			default:
				return c.ErrCorrupt
			}
		}
		switch link.Visibility {
		case f.Visible, f.Deleted, f.Hidden, f.Unknown:
		default:
			return c.ErrCorrupt
		}
	}
	for _, r := range obj.Runs {
		if !f.ValidText(r.Member, 1024) || !f.ValidText(string(r.State), 64) || !f.ValidText(r.Reason, 2048) {
			return c.ErrCorrupt
		}
		if u := r.Unit; u != nil {
			if !f.ValidText(u.Codec, 32) || len(u.Inputs) > 256 {
				return c.ErrCorrupt
			}
			for _, part := range u.Inputs {
				if !f.ValidText(part.Member, 1024) {
					return c.ErrCorrupt
				}
			}
		}
	}
	for _, finding := range obj.Evidence {
		if !validFinding(finding) {
			return c.ErrCorrupt
		}
	}
	return nil
}

// File classifies a metadata-derived object. A complete mapping does not imply
// content authenticity. Verification of exported bytes is a distinct property.
func File(ctx context.Context, vol f.Volume, q c.Request, driver string, probe c.Probe, obj c.Object) (c.Candidate, error) {
	var x c.Candidate
	if e := validateObject(obj, probe); e != nil {
		return x, e
	}
	x = c.Candidate{StorageVersion: obj.Key.StorageVersion, ID: FileID(driver, obj.Key), Driver: driver, ViewID: vol.ID(), File: &obj,
		Region: c.Span{Length: obj.Size}, Grade: "unverified", Provenance: "unknown", Disposition: "withheld", Version: "unknown"}
	if obj.Key.Snapshot != "" {
		x.Version = obj.Key.Snapshot
	}
	for _, link := range obj.Links {
		if link.Proven {
			x.Provenance = "linked"
			break
		}
	}
	x.Evidence = append(x.Evidence, obj.Evidence...)
	if q.ListOnly {
		if obj.Size > 0 {
			if _, e := vol.MapObjectLimit(x.ID, obj, q.MaxExpanded); e != nil && e != c.ErrBudget {
				return c.Candidate{}, e
			}
		}
		x.Grade = "listed"
		x.Disposition = "listed"
		x.Evidence = append(x.Evidence, c.Finding{Check: "content", Result: "not_checked", Reason: "metadata listing only, file body not verified"})
		return x, nil
	}
	if obj.Unresolved != "" {
		x.Evidence = append(x.Evidence, c.Finding{Check: "recovery", Result: "unresolved", Reason: obj.Unresolved})
		return x, nil
	}
	compare := startComparison(q, Allowed(q, obj) && obj.Fragment == nil, 0)
	hypothetical := HasAssumedZero(obj)
	if hypothetical {
		if !acceptsGap(q, obj) {
			return c.Candidate{}, c.ErrGrant
		}
		// Hash conditional renderings even when the user did not supply a
		// reference. Recompute this exact hash during publication.
		compare.h = sha256.New()
	}
	if obj.Size > 0 {
		view, e := vol.MapObjectLimit(x.ID, obj, q.MaxExpanded)
		if e == c.ErrBudget {
			x.Evidence = append(x.Evidence, c.Finding{Check: "expanded-size", Result: "skipped", Reason: "compression units exceed the file expansion budget"})
			return x, nil
		}
		if e != nil {
			return c.Candidate{}, e
		}
		if obj.Size > q.MaxRecord {
			x.Evidence = append(x.Evidence, c.Finding{Check: "size", Result: "skipped", Reason: "file exceeds record limit"})
			return x, nil
		}
		historyGap := false
		e = view.Read(ctx, x.Region, func(p content.Piece) error {
			rendered, err := content.RenderAssumption(p)
			if err != nil {
				return err
			}
			if p.State == c.AssumedZero {
				x.AssumedZero += p.Length
			}
			compare.add(rendered)
			if p.State == c.Missing && p.Reason == content.HistoricalGap {
				historyGap = true
			}
			x.Content = content.AppendExtent(x.Content, p.Extent)
			if len(x.Content) > 32768 {
				return c.ErrBudget
			}
			if p.State == c.Data || p.State == c.Zero || content.Reconstructed(p.Extent) || content.Decoded(p.Extent) {
				x.Readable += int64(len(p.Bytes))
			}
			return nil
		})
		if e != nil {
			return c.Candidate{}, e
		}
		if historyGap {
			x.Evidence = append(x.Evidence, c.Finding{Check: "allocation-history", Result: "unknown", Reason: content.HistoricalGap})
		}
	}
	if hypothetical {
		x.Grade = "hypothesis"
		if compare.h == nil || compare.next != obj.Size {
			return c.Candidate{}, c.ErrIdentity
		}
		x.HypothesisSHA256 = hex.EncodeToString(compare.h.Sum(nil))
		if !ValidHypothesis(q, x) {
			return c.Candidate{}, c.ErrCorrupt
		}
		x.Evidence = append(x.Evidence, c.Finding{Check: "unobserved intervals", Result: "hypothesis", Reason: "candidate digest includes explicitly assumed zero bytes, original layout not established"})
		if Allowed(q, obj) {
			x.Disposition = "hypothesis"
		}
	} else if obj.Fragment == nil && !obj.RequirePartial && x.Readable == obj.Size {
		x.Grade = "mapped"
		x.Evidence = append(x.Evidence, c.Finding{Check: "mapping", Result: "passed", Reason: "all logical spans accounted for, content not independently authenticated"})
		if Allowed(q, obj) {
			x.Disposition = "mapped"
		}
	} else {
		x.Grade = "partial"
		why := "one or more spans unavailable or inferred"
		if obj.RequirePartial {
			why = "known logical size but insufficient proof for whole-file delivery"
		}
		if obj.Fragment != nil {
			why = "fragment at " + obj.Fragment.String() + " has no authenticated original length"
		}
		x.Evidence = append(x.Evidence, c.Finding{Check: "mapping", Result: "unknown", Reason: why})
		if x.Readable > 0 && q.AllowPartial && Allowed(q, obj) {
			x.Disposition = "fragments"
		}
	}
	if !Allowed(q, obj) {
		reason := "no qualifying directory proof or live object outside request"
		if obj.RequirePartial {
			reason = "only an explicitly authorized partial export is eligible"
		}
		if obj.RequireDigest && len(q.MatchSHA256) == 0 {
			reason = "independent whole-file SHA-256 required for this mapping"
		}
		x.Evidence = append(x.Evidence, c.Finding{Check: "delivery", Result: "withheld", Reason: reason})
	}
	compare.finish(q, &x)
	return x, nil
}
