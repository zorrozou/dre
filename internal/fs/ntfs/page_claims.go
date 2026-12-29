package ntfs

import (
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Count claims before the normal metadata exclusions are coalesced.
// A page is eligible only if its entire allocation run was registered
// once, with no overlap from a system mapping, list or ordinary stream.
type pageClaims struct {
	runs    []f.Span
	single  map[f.Span]bool
	unknown bool
}

const maxIndexClaims = 1 << 18

func (c *pageClaims) observe(d *disk, r record) {
	if c.unknown {
		return
	}
	if !r.live() {
		c.unknown = true
		return
	}
	// reserveRecord already covers these in full.
	if r.directory() || extended(r) || r.base != 0 && reference(r.base).index < 16 {
		return
	}
	for _, a := range r.attrs {
		if a.kind != dataAttr || !a.nonresident {
			continue
		}
		parts, e := d.segment(a, d.m.ID, true)
		if e != nil {
			c.unknown = true
			return
		}
		for _, part := range parts {
			if part.State != f.Data {
				continue
			}
			if len(c.runs) >= maxIndexClaims {
				c.unknown = true
				return
			}
			c.runs = append(c.runs, f.Span{Offset: part.Physical, Length: part.Length})
		}
	}
}

func (c *pageClaims) seal(d *disk) {
	if c.unknown || d.unknownMetadata > 0 || d.unavailable > 0 ||
		len(c.runs)+len(d.system)+len(d.lists) > maxIndexClaims {
		*c = pageClaims{unknown: true}
		return
	}
	rows := append(c.runs, d.system...)
	rows = append(rows, d.lists...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Offset < rows[j].Offset })
	c.single = make(map[f.Span]bool)
	var end int64
	for i, row := range rows {
		if row.Offset >= end && (i+1 == len(rows) || rows[i+1].Offset >= row.End()) {
			c.single[row] = true
		}
		end = max(end, row.End())
	}
	c.runs = nil
}
