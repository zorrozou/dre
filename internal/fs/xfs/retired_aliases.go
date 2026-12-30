package xfs

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Match one rename and each individual loss of a link to the ordered
// cores of the same inode. Older names remain historical observations.
// Neither directory order nor a matching byte count implies an extent.
func retiredAliasNames(h []inode, links []f.Link) bool {
	if len(h) < 6 || len(h) > 14 {
		return false
	}
	first := h[len(h)-1]
	if first.links < 2 || first.links > 8 || len(links) != int(first.links)+1 {
		return false
	}
	type name struct{ path, raw string }
	seen := map[name]bool{}
	changes := map[uint64]f.NameChange{}
	for _, link := range links {
		v := link.Change
		id := name{link.Path, link.Original.Hex}
		if link.Proven || link.Parent == "" || link.Parent != links[0].Parent || link.Path == "" || link.Visibility != f.Deleted || v.Timeline != "xlog" || v.Observed < first.lsn || v.Observed >= v.Changed || seen[id] || changes[v.Changed].Changed != 0 {
			return false
		}
		seen[id] = true
		changes[v.Changed] = v
	}
	renamed := false
	for i := 2; i < len(h)-1; i++ {
		current, earlier := h[i], h[i+1]
		if i >= 3 && (!current.linkedCore || current.coreOnly || current.releaseMapped || current.links == 0 || len(current.body) != 0) {
			return false
		}
		delta, ok := changes[current.lsn]
		if !ok {
			// An fsync before the rename can record an unchanged inode core.
			// No other skipped transition or count change is accepted.
			if i != len(h)-2 || current.links != earlier.links || !renamed {
				return false
			}
			continue
		}
		delete(changes, current.lsn)
		switch {
		case i == 2:
			if delta.Kind != f.LastUnlink || earlier.links != 1 || delta.Observed < earlier.lsn {
				return false
			}
		case delta.Kind != f.AliasRemoved:
			return false
		case earlier.links == current.links:
			if renamed || current.links != first.links {
				return false
			}
			renamed = true
		case earlier.links > current.links && earlier.links-current.links == 1:
			if renamed || delta.Observed < earlier.lsn {
				return false
			}
		default:
			return false
		}
	}
	return renamed && len(changes) == 0
}

// A rename leaves the link count unchanged. Ensure the short directory
// actually gained one alias for this inode and kept all the others.
// Every later removal must leave exactly the names implied by the core.
func (s *scanner) shortAliases(parent, stamp, number uint64) (map[string]bool, bool) {
	dir, ok := aliasCommit(s.hist[parent], stamp)
	if !ok || dir.number != parent || dir.mode != directory || dir.format != local || dir.links == 0 {
		return nil, false
	}
	rows, _, err := s.d.short(dir)
	if err != nil {
		return nil, false
	}
	out := make(map[string]bool)
	for _, item := range rows {
		if item.number != number {
			continue
		}
		if item.kind != 0 && item.kind != 1 || item.name == "" || out[item.name] {
			return nil, false
		}
		out[item.name] = true
	}
	return out, true
}

func (s *scanner) verifyAliasCounts(h []inode, links []f.Link) bool {
	for _, link := range links {
		event := link.Change
		parent, err := strconv.ParseUint(link.Parent, 10, 64)
		if err != nil || parent == 0 {
			return false
		}
		current, ok := aliasCommit(h, event.Changed)
		if !ok {
			return false
		}
		before, ok := s.shortAliases(parent, event.Observed, current.number)
		if !ok {
			return false
		}
		after, ok := s.shortAliases(parent, event.Changed, current.number)
		if !ok || len(after) != int(current.links) {
			return false
		}
		gone := 0
		for name := range before {
			if !after[name] {
				gone++
			}
		}
		if gone != 1 || len(before) < len(after) || len(before)-len(after) > 1 {
			return false
		}
		if len(before) == len(after) && current.links != h[len(h)-1].links {
			return false
		}
	}
	return true
}

func (s *scanner) retiredAliases(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	d := s.d
	h, detail := retirementClears(h)
	if !d.canCheckRetirement() || s.usage == nil || !retirementPrefix(now, h, d.logHead) || !retiredAliasNames(h, s.links[now.number]) || !s.verifyAliasCounts(h, s.links[now.number]) {
		return none, nil, nil
	}
	first := h[len(h)-1]
	x, e := d.extent(first.body)
	if e != nil || x.logical != 0 || x.unwritten || x.length != (first.size-1)/d.block+1 || uint64(x.length) != first.forkBlocks {
		return none, nil, nil
	}
	area := f.Span{Offset: x.physical * d.block, Length: x.length * d.block}
	runs, e := d.mapping(ctx, first, true)
	if e != nil && !isolated(e) {
		return none, nil, e
	}
	if e != nil || len(runs) != 1 || runs[0].State != f.Data || runs[0].Member != d.m.ID || runs[0].Physical != area.Offset || runs[0].Offset != 0 || runs[0].Length != first.size {
		return none, nil, nil
	}
	// All later records are inode cores only. Any other logged claim
	// overlapping even one byte of the extent rules out this inference.
	found := false
	e = s.usage.Visit(ctx, d.m.View.Descriptor(), area, func(_ int, v u.Observation) error {
		if found || !v.Confirmed || v.Kind != u.Claimed || v.At != logged(first) || v.Owner != owner(first) || v.Span != area {
			return f.ErrGap
		}
		found = true
		return nil
	})
	if e != nil && !isolated(e) {
		return none, nil, e
	}
	if e != nil || !found {
		return none, nil, nil
	}
	return first, &f.Finding{Check: "XFS linked core retirement", Result: "corroborated", Reason: fmt.Sprintf("extent %016x matches the retired slot, one rename and %d link removals end at %016x, cleared %016x, retired %016x, unobserved overwrites remain possible", first.lsn, first.links, h[2].lsn, h[1].lsn, h[0].lsn) + detail}, nil
}

// A last linked core with no fork can resemble an ordinary metadata
// update followed by an empty checkpoint. An observed loss of the sole
// name in the same commit contradicts that shortcut unless the directory
// also shows a replacement name for the same object. Do not infer a
// cross-directory move to justify an otherwise unsupported history.
func (s *scanner) ambiguousFinalCore(h []inode, links []f.Link) bool {
	if !s.d.canCheckRetirement() || len(h) < 4 || h[1].mode != regular || h[1].links != 0 || h[1].size != 0 || h[1].count != 0 || h[2].links == 0 || h[3].links != 1 || len(h[2].body) != 0 {
		return false
	}
	for _, link := range links {
		event := link.Change
		if link.Visibility != f.Deleted || link.Proven || event.Timeline != "xlog" || event.Kind != f.AliasRemoved || event.Observed < h[3].lsn || event.Changed != h[2].lsn {
			continue
		}
		parent, err := strconv.ParseUint(link.Parent, 10, 64)
		if err != nil {
			return true
		}
		dir, ok := aliasCommit(s.hist[parent], event.Changed)
		if !ok || dir.mode != directory || dir.format != local {
			continue
		}
		rows, _, err := s.d.short(dir)
		if err != nil {
			return true
		}
		for _, item := range rows {
			if item.number == h[2].number && h[2].links == 1 {
				return false
			}
		}
		return true
	}
	return false
}
