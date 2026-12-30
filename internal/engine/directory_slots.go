package engine

import (
	"encoding/hex"
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// An explicit method can return directories stored in inode records
// and contiguous blocks larger than an allocation unit. This evidence
// has no journal replay, no file runs and no authority to export.
func validSlottedReport(r *c.DirectoryReport, w c.Span, opt f.DirectoryOptions) bool {
	if r == nil || r.Status != "partial" || len(r.Issues) > 96 || len(r.Pages)+len(r.Entries) > opt.Limit ||
		r.Suppressed < 0 || r.Unmatched < 0 || r.Uninitialized != 0 || r.Scanned != 0 || r.Unreadable != 0 {
		return false
	}
	if !r.Probe.Matched || r.Probe.Unsupported != "" {
		return len(r.Pages) == 0 && len(r.Entries) == 0
	}
	b := r.BlockSize
	if r.Volume == "" || r.Volume != r.Probe.VolumeID || b != r.Probe.BlockSize || b < 512 || b > 65536 || b&(b-1) != 0 {
		return false
	}
	owners := map[string]bool{}
	var regions []c.Span
	var recordSize int64
	for _, p := range r.Pages {
		a := p.InodeRecord
		if p.Journal != nil || p.State != "active" || p.Checksum != "unavailable" || p.Owner == "" ||
			owners[p.Owner] || p.Generation == "" || p.Parent == "" || !f.ValidText(p.Owner, 128) || !f.ValidText(p.Generation, 128) || !f.ValidText(p.Parent, 128) || !w.Contains(p.Span) ||
			a == nil || a.Length < 128 || a.Length > b || a.Length&(a.Length-1) != 0 || a.Offset%a.Length != 0 ||
			!w.Contains(*a) || recordSize != 0 && a.Length != recordSize {
			return false
		}
		owners[p.Owner] = true
		recordSize = a.Length
		regions = append(regions, *a)
		switch p.Kind {
		case "short":
			if !a.Contains(p.Span) {
				return false
			}
		case "block":
			if p.Length < b || p.Length > 65536 || p.Length&(p.Length-1) != 0 || p.Offset%b != 0 {
				return false
			}
			regions = append(regions, p.Span)
		default:
			return false
		}
	}
	sort.Slice(regions, func(i, j int) bool { return regions[i].Offset < regions[j].Offset })
	for i := 1; i < len(regions); i++ {
		if regions[i].Offset < regions[i-1].End() {
			return false
		}
	}
	prev := -1
	var end, until int64
	var gap c.Span
	for _, e := range r.Entries {
		s := e.Slot
		if e.Release != nil || s == nil || e.Page < 0 || e.Page >= len(r.Pages) || e.Page < prev || e.Object == "" ||
			!f.ValidText(e.Object, 128) || len(e.NameHex) > 510 || s.ObjectBytes != 4 && s.ObjectBytes != 8 {
			return false
		}
		p := r.Pages[e.Page]
		data, err := hex.DecodeString(e.NameHex)
		label, ok := (names.Path{}).Child(string(data))
		if err != nil || !ok || label.String() != e.Display || hex.EncodeToString(data) != e.NameHex {
			return false
		}
		pos := c.Span{Offset: e.Offset, Length: s.Length}
		if !p.Contains(pos) || s.Length < int64(s.ObjectBytes+len(data)+1) {
			return false
		}
		if e.Page != prev {
			end, until = p.Offset, p.Offset
			gap = c.Span{}
			prev = e.Page
		}
		if pos.Offset < end {
			return false
		}
		end = pos.End()
		if e.Kind != "file" && e.Kind != "directory" && !(s.Unused != nil && e.Kind == "unknown") {
			return false
		}
		if p.Kind == "block" {
			if len(s.NameHash) != 8 {
				return false
			}
			h, err := hex.DecodeString(s.NameHash)
			if pos.Offset%8 != 0 || pos.Length%8 != 0 || s.TagOffset == nil || err != nil || len(h) != 4 || hex.EncodeToString(h) != s.NameHash {
				return false
			}
		} else if s.Unused != nil || s.TagOffset != nil || s.NameHash != "" {
			return false
		}
		if s.Unused == nil {
			if !opt.IncludeLive || e.Evidence != "row" || e.Target != "allocated" || pos.Offset < until ||
				s.TagOffset != nil && (*s.TagOffset != pos.Offset || s.ObjectBytes != 8) {
				return false
			}
			until = end
			gap = c.Span{}
			continue
		}
		u := *s.Unused
		if e.Evidence != "slack" || e.Target != "deleted" || !p.Contains(u) || u.Offset%8 != 0 || u.Length%8 != 0 ||
			!u.Contains(pos) || s.TagOffset == nil || (*s.TagOffset != pos.Offset && *s.TagOffset != u.Offset) ||
			(pos.Offset == u.Offset) != (s.ObjectBytes == 4) {
			return false
		}
		if u != gap {
			if u.Offset < until {
				return false
			}
			gap = u
			until = u.End()
		}
	}
	return true
}
