package engine

import (
	"encoding/binary"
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
	return validSlottedEvidence(r, w, opt, false)
}
func validSlottedEvidence(r *c.DirectoryReport, w c.Span, opt f.DirectoryOptions, untracked bool) bool {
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
	type leafBudget struct {
		live, slack int
		seen        map[string]bool
		active      map[string]bool
	}
	limits := map[string]*leafBudget{}
	routes := map[string]*directoryNodeCounts{}
	groupEnd := 0
	remaining := opt.Limit - len(r.Pages) - len(r.Entries)
	for i, p := range r.Pages {
		a := p.InodeRecord
		if p.Journal != nil || p.State != "active" || p.Checksum != "unavailable" || p.Owner == "" ||
			p.Generation == "" || p.Parent == "" || !f.ValidText(p.Owner, 128) || !f.ValidText(p.Generation, 128) || !f.ValidText(p.Parent, 128) || !w.Contains(p.Span) ||
			a == nil || a.Length < 128 || a.Length > b || a.Length&(a.Length-1) != 0 || a.Offset%a.Length != 0 ||
			!w.Contains(*a) || recordSize != 0 && a.Length != recordSize {
			return false
		}
		recordSize = a.Length
		if (p.Leaf != nil) != (p.Kind == "leaf-data") || (p.Mapping != nil || p.Node != nil) && (p.Leaf == nil || p.Leaf.Ordinal != 0) {
			return false
		}
		if i >= groupEnd {
			if owners[p.Owner] {
				return false
			}
			owners[p.Owner] = true
			regions = append(regions, *a)
			if u := p.Leaf; u != nil {
				logical := u.Pages
				if u.LogicalPages != 0 {
					if u.LogicalPages <= u.Pages || u.Pages < 2 {
						return false
					}
					logical = u.LogicalPages
				}
				if u.Ordinal != 0 || u.Pages < 1 || logical > 4096 || u.Pages > len(r.Pages)-i ||
					u.Entries < 2 || u.Entries > 1<<18 || u.Stale < 0 || u.Stale > u.Entries-2 ||
					u.Index.Length != p.Length || u.Index.Offset%b != 0 || !w.Contains(u.Index) ||
					p.Length > (16<<20)/int64(logical) || !checkDirectoryNode(p, w, b, logical, &remaining, &regions) ||
					len(u.IndexSHA256) != 64 {
					return false
				}
				hash, e := hex.DecodeString(u.IndexSHA256)
				if e != nil || hex.EncodeToString(hash) != u.IndexSHA256 {
					return false
				}
				if u.MappingPages < 0 || u.MappingPages > 64 || u.MappingPages > remaining || (u.MappingPages > 0) != (p.Mapping != nil) {
					return false
				}
				if p.Mapping != nil {
					if len(p.Mapping.Blocks) != u.MappingPages {
						return false
					}
					for _, mp := range p.Mapping.Blocks {
						if mp.Length != b || mp.Offset%b != 0 || !w.Contains(mp.Span) || len(mp.SHA256) != 64 {
							return false
						}
						h, err := hex.DecodeString(mp.SHA256)
						if err != nil || hex.EncodeToString(h) != mp.SHA256 {
							return false
						}
						regions = append(regions, mp.Span)
					}
					remaining -= u.MappingPages
				}
				if p.Node != nil {
					routes[p.Owner] = &directoryNodeCounts{node: p.Node}
				}
				groupEnd = i + u.Pages
				if last := r.Pages[groupEnd-1].Leaf; last == nil || last.Ordinal != logical-1 {
					return false
				}
				regions = append(regions, u.Index)
				limits[p.Owner] = &leafBudget{u.Entries - u.Stale - 2, u.Stale, make(map[string]bool), make(map[string]bool)}
				for j := 1; j < u.Pages; j++ {
					next := r.Pages[i+j]
					want := *u
					if next.Leaf == nil || next.Leaf.Ordinal <= r.Pages[i+j-1].Leaf.Ordinal || next.Leaf.Ordinal >= logical {
						return false
					}
					if p.Node != nil {
						width := int((p.Length - 16) / 2)
						if next.Leaf.Ordinal/width > 1+r.Pages[i+j-1].Leaf.Ordinal/width {
							return false
						}
					}
					want.Ordinal = next.Leaf.Ordinal
					if *next.Leaf != want || next.InodeRecord == nil || *next.InodeRecord != *a ||
						next.Owner != p.Owner || next.Generation != p.Generation || next.Parent != p.Parent || next.Length != p.Length {
						return false
					}
				}
			}
		}
		switch p.Kind {
		case "short":
			if !a.Contains(p.Span) {
				return false
			}
		case "block", "leaf-data":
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
	if !validUntrackedSlots(r, w, recordSize, regions, owners, untracked) {
		return false
	}
	prev := -1
	var end, until int64
	var gap c.Span
	for _, e := range r.Entries {
		s := e.Slot
		if e.Release != nil || e.FileRelease != nil || s == nil || e.Page < 0 || e.Page >= len(r.Pages) || e.Page < prev || e.Object == "" ||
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
		if lim := limits[p.Owner]; lim != nil {
			first := int64(16)
			if p.Leaf.Ordinal == 0 {
				first = 48
			}
			if pos.Offset-p.Offset < first || s.Unused != nil && s.Unused.Offset-p.Offset < first {
				return false
			}
			if s.Unused != nil {
				lim.slack--
				if lim.slack < 0 || lim.seen[s.NameHash] || lim.active[s.NameHash] {
					return false
				}
				lim.seen[s.NameHash] = true
			} else {
				lim.live--
				if lim.live < 0 || lim.seen[s.NameHash] {
					return false
				}
				lim.active[s.NameHash] = true
			}
		}
		if p.Kind == "block" || p.Kind == "leaf-data" {
			if len(s.NameHash) != 8 {
				return false
			}
			h, err := hex.DecodeString(s.NameHash)
			if pos.Offset%8 != 0 || pos.Length%8 != 0 || s.TagOffset == nil || err != nil || len(h) != 4 || hex.EncodeToString(h) != s.NameHash {
				return false
			}
			if x := routes[p.Owner]; x != nil {
				if s.Unused != nil {
					x.slack = append(x.slack, binary.BigEndian.Uint32(h))
				} else {
					x.live = append(x.live, binary.BigEndian.Uint32(h))
				}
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
		if e.Evidence != "slack" || e.Target != "deleted" && e.Target != "untracked" || !p.Contains(u) || u.Offset%8 != 0 || u.Length%8 != 0 ||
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
	for _, x := range routes {
		if !x.fits(x.live, false) || !x.fits(x.slack, true) {
			return false
		}
	}
	return true
}
