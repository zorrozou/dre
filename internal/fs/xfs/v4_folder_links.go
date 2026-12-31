package xfs

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A live name list larger than the entire report may still contain
// useful parent edges. Keep only targets already in the ownership census.
// No directory entry can cause a new inode or data read.
type v4FolderLinks struct {
	owners  map[uint64]bool
	pending map[string]v4FolderLink
	omitted map[string]v4Omission
}

type v4Omission struct {
	issue int
	live  int
}

type v4FolderLink struct {
	source string
	row    f.DirectoryEntry
}

func newV4FolderLinks(dirs []v4DirectoryRef) *v4FolderLinks {
	v := &v4FolderLinks{owners: make(map[uint64]bool, len(dirs)), pending: make(map[string]v4FolderLink), omitted: make(map[string]v4Omission)}
	for _, r := range dirs {
		v.owners[r.number] = true
	}
	return v
}

// Record at most one claim per target. An empty source marks conflicting
// links or an inconsistent type, and cannot be replaced by a later match.
func (v *v4FolderLinks) collect(d *disk, page int, p f.DirectoryPage, rows []entry, local map[string]v4FolderLink) {
	for _, r := range rows {
		if !v.owners[r.number] || r.number == d.root {
			continue
		}
		key := v4ID(r.number)
		_, prior := local[key]
		local[key] = v4FolderLink{}
		if prior || r.name == "." || r.name == ".." || r.kind != 0 && r.kind != 2 {
			continue
		}
		at := p.Offset + int64(r.slot)*8
		slot := &f.DirectorySlot{Length: d.v4EntrySize(len(r.name)), ObjectBytes: 8, NameHash: fmt.Sprintf("%08x", directoryHash(r.name)), TagOffset: &at}
		r.kind = 2
		row, ok := v4Observation(r, at, slot)
		if !ok {
			continue
		}
		row.Page = page
		local[key] = v4FolderLink{source: p.Owner, row: row}
	}
}

// Stage claims only after all directory data, index and slack checks passed.
func (v *v4FolderLinks) stage(owner string, issue, live int, local map[string]v4FolderLink) {
	v.omitted[owner] = v4Omission{issue: issue, live: live}
	for key, link := range local {
		if _, seen := v.pending[key]; seen {
			link = v4FolderLink{}
		}
		v.pending[key] = link
	}
}

// Upgrade the baseline as a single group, never on a first-come basis.
// If optional links do not fit, retain exactly the original partial report.
func (c *v4Catalog) includeFolderLinks(ctx context.Context, mappingPages int) error {
	v, r := c.links, c.report
	if !c.options.IncludeLive || v == nil || len(v.pending) == 0 {
		return ctx.Err()
	}
	parents := make(map[string]string)
	for _, p := range r.Pages {
		if p.State != "active" {
			continue
		}
		if old, ok := parents[p.Owner]; ok && old != p.Parent {
			parents[p.Owner] = ""
		} else {
			parents[p.Owner] = p.Parent
		}
	}
	for _, row := range r.Entries {
		if row.Target == "allocated" {
			delete(parents, row.Object)
		}
	}
	var extra []f.DirectoryEntry
	kept := make(map[string]int)
	for object, x := range v.pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if x.source == "" || x.source == object || parents[object] != x.source {
			continue
		}
		note, ok := v.omitted[x.source]
		if !ok || note.issue < 0 || note.issue >= len(r.Issues) {
			continue
		}
		p := x.row.Page
		if p < 0 || p >= len(r.Pages) || r.Pages[p].Owner != x.source || r.Pages[p].Kind != "leaf-data" {
			return f.ErrCorrupt
		}
		kept[x.source]++
		extra = append(extra, x.row)
	}
	if len(extra) == 0 || mappingPages+len(r.Pages)+len(r.Entries)+len(extra) > c.options.Limit {
		return ctx.Err()
	}
	proposed := *r
	proposed.Entries = append(slices.Clone(r.Entries), extra...)
	slices.SortFunc(proposed.Entries, func(x, y f.DirectoryEntry) int {
		if x.Page != y.Page {
			return cmp.Compare(x.Page, y.Page)
		}
		return cmp.Compare(x.Offset, y.Offset)
	})
	proposed.Issues = slices.Clone(r.Issues)
	for owner, n := range kept {
		note := v.omitted[owner]
		if n > note.live || int64(n) > proposed.Suppressed {
			return f.ErrCorrupt
		}
		proposed.Issues[note.issue].Reason = fmt.Sprintf("inode %s exceeds the directory report capacity, %d live names withheld, %d corroborated directory names retained", owner, note.live-n, n)
		proposed.Suppressed -= int64(n)
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	// The engine independently enforces this serialized report limit.
	data, e := json.Marshal(&proposed)
	if e != nil {
		return e
	}
	if len(data) <= 10<<20 {
		*r = proposed
	}
	return ctx.Err()
}
