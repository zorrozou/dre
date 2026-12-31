package xfs

import (
	"bytes"
	"context"
	"maps"
	"path"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A cleared slot supplies no location evidence. Require all referenced
// names of the same directory version, not only the two being compared.
func retirementNames(rows []entry, parent, root uint64) map[string]uint64 {
	if root == 0 || parent == 0 || parent == root || len(rows) > 256 {
		return nil
	}
	names := make(map[string]uint64, len(rows))
	for _, r := range rows {
		if r.kind != 1 || r.number == 0 || r.number == parent || r.number == root || r.name == "" || r.name == "." || r.name == ".." || strings.ContainsAny(r.name, "/\x00") || names[r.name] != 0 {
			return nil
		}
		names[r.name] = r.number
	}
	return names
}

func (s *scanner) retirementImage(ctx context.Context, parent, stamp uint64) (inode, map[string]uint64, error) {
	v, ok := aliasCommit(s.hist[parent], stamp)
	if !ok || v.number != parent || v.mode != directory || v.links == 0 || v.gen == 0 || v.birth == 0 || stamp>>32 != 1 || stamp >= s.d.logHead {
		return inode{}, nil, nil
	}
	rows, err := s.pastEntries(ctx, v, s.d.root)
	if err != nil || rows == nil {
		return inode{}, nil, err
	}
	return v, retirementNames(rows, parent, s.d.root), nil
}

// Read only checked versions of an allocated directory immediately
// below the root. Stop on ambiguous stamps, a split lineage or a missing
// record. Include intervening images so a reassignment cannot bridge a
// missing name. The returned maps are private to this one decision.
func (s *scanner) retirementChanges(ctx context.Context, l f.Link, first uint64) ([]map[string]uint64, error) {
	parent, e := strconv.ParseUint(l.Parent, 10, 64)
	if e != nil || parent == 0 || !s.d.allocated(parent) || l.Original.Encoding != "" || l.Change.Timeline != "xlog" || l.Proven || l.Visibility != f.Deleted {
		return nil, nil
	}
	observed, changed := l.Change.Observed, l.Change.Changed
	if first >= observed || observed >= changed {
		return nil, nil
	}
	records := s.hist[parent]
	if len(records) < 3 || len(records) > 256 {
		return nil, nil
	}
	live, e := s.d.inodeAt(ctx, parent)
	if e != nil {
		if isolated(e) {
			return nil, nil
		}
		return nil, e
	}
	if live.mode != directory || live.links == 0 || live.realtime || live.format != local && (live.format != extents || live.count != 1 || live.size != s.d.dirBlock) || live.lsn != records[0].lsn {
		return nil, nil
	}
	rows, e := s.d.dirEntries(ctx, live, s.d.root)
	if e != nil {
		if isolated(e) {
			return nil, nil
		}
		return nil, e
	}
	current := retirementNames(rows, parent, s.d.root)
	if current == nil {
		return nil, nil
	}
	var images []map[string]uint64
	for i, h := range records {
		if h.lsn < first {
			break
		}
		if i > 0 && records[i-1].lsn <= h.lsn {
			return nil, nil
		}
		v, names, err := s.retirementImage(ctx, parent, h.lsn)
		if err != nil {
			return nil, err
		}
		if names == nil || v.gen != live.gen || v.birth != live.birth || v.format != live.format || v.realtime {
			return nil, nil
		}
		if v.format == extents && (len(v.body) != 16 || len(live.body) < 16 || !bytes.Equal(v.body, live.body[:16])) {
			return nil, nil
		}
		if i == 0 && (v.size != live.size || !maps.Equal(current, names) || v.format == local && !bytes.Equal(v.body[:v.size], live.body[:live.size])) {
			return nil, nil
		}
		if h.lsn > changed {
			continue
		}
		if len(images) == 0 && h.lsn != changed || len(images) == 1 && h.lsn != observed || len(images) >= 16 {
			return nil, nil
		}
		images = append(images, names)
		if h.lsn == first && len(images) >= 3 {
			return images, nil
		}
	}
	return nil, nil
}

func uniqueAlias(names map[string]uint64, number uint64) string {
	var name string
	for k, n := range names {
		if n != number {
			continue
		}
		if name != "" {
			return ""
		}
		name = k
	}
	return name
}

func (s *scanner) finalNames(ctx context.Context, now inode, h []inode) (string, error) {
	if (!s.d.aliasRelease && !s.d.wideRelease) || !s.d.reflink || len(h) < 4 || len(now.body) < 16 || len(bytes.TrimRight(now.body, "\x00")) != 0 {
		return "", nil
	}
	ids := s.links[now.number]
	if len(h) >= 5 && h[4].links == 2 {
		// Exactly two names at the first observation. One survives unchanged
		// into the next commit before the last name is removed.
		var drop, last f.Link
		for _, l := range ids {
			if l.Change.Changed == h[3].lsn {
				if drop.Parent != "" || l.Change.Kind != f.AliasRemoved || l.Change.Observed != h[4].lsn || l.Change.Timeline != "xlog" || l.Proven || l.Visibility != f.Deleted || l.Original.Encoding != "" {
					return "", nil
				}
				drop = l
			}
			if l.Change.Changed == h[2].lsn {
				if last.Parent != "" || l.Change.Kind != f.LastUnlink || l.Change.Observed != h[3].lsn {
					return "", nil
				}
				last = l
			}
		}
		if last.Parent == "" || last.Parent != drop.Parent || path.Dir(last.Path) != path.Dir(drop.Path) || last.Path == drop.Path {
			return "", nil
		}
		images, e := s.retirementChanges(ctx, last, h[4].lsn)
		if e != nil || len(images) != 3 {
			return "", e
		}
		after, middle, before := images[0], images[1], images[2]
		one, two := path.Base(drop.Path), path.Base(last.Path)
		if before[one] != now.number || uniqueAlias(middle, now.number) != two {
			return "", nil
		}
		delete(before, one)
		if !maps.Equal(before, middle) {
			return "", nil
		}
		delete(middle, two)
		if !maps.Equal(middle, after) {
			return "", nil
		}
		return "empty physical fork, two hard links independently removed in adjacent directory images", nil
	}
	if len(h) != 4 || len(ids) != 1 {
		return "", nil
	}
	l := ids[0]
	if l.Change.Kind != f.NameReassigned || l.Change.Changed != h[2].lsn {
		return "", nil
	}
	images, e := s.retirementChanges(ctx, l, h[3].lsn)
	if e != nil || len(images) < 3 {
		return "", e
	}
	replacement := reassignedTarget(images, now.number, path.Base(l.Path))
	if replacement == 0 {
		return "", nil
	}
	return s.liveReplacement(ctx, l, replacement, h[3].lsn)
}

// stagedReplacement covers a single-link target created empty in the
// same commit as the incoming file's complete mapping. The target's
// full allocation is separately committed. Recheck every parent image
// all the way to the empty creation, including the later allocation.
// aliasUnlink must also prove the whole allocation and its release.
func (s *scanner) stagedReplacement(ctx context.Context, now inode, h []inode, empty uint64) (string, error) {
	d := s.d
	if empty == 0 || len(h) != 4 || !d.reflink || !d.aliasRelease || d.block != 4096 || empty >= h[3].lsn ||
		len(now.body) < 16 || len(bytes.TrimRight(now.body, "\x00")) != 0 {
		return "", nil
	}
	links := s.links[now.number]
	if len(links) != 1 {
		return "", nil
	}
	l := links[0]
	if l.Change.Kind != f.NameReassigned || l.Change.Changed != h[2].lsn || h[3].lsn >= l.Change.Observed {
		return "", nil
	}
	parent, e := strconv.ParseUint(l.Parent, 10, 64)
	if e != nil {
		return "", nil
	}
	atAllocation, ok := aliasCommit(s.hist[parent], h[3].lsn)
	if !ok || atAllocation.format != local {
		return "", nil
	}
	images, e := s.retirementChanges(ctx, l, empty)
	if e != nil || len(images) < 4 {
		return "", e
	}
	replacement := reassignedTarget(images, now.number, path.Base(l.Path))
	if replacement == 0 || len(s.hist[replacement]) != 2 {
		return "", nil
	}
	proof, e := s.liveReplacement(ctx, l, replacement, empty)
	if e != nil || proof == "" {
		return "", e
	}
	return proof + ", both names present from empty target creation through separate allocation", nil
}

// Only the rename-over may distinguish the two complete final images.
// Both objects must have had a single, unchanged name in every earlier
// image, including any available between allocation and reassignment.
func reassignedTarget(images []map[string]uint64, number uint64, name string) uint64 {
	if len(images) < 3 || name == "" || number == 0 {
		return 0
	}
	after, middle := images[0], images[1]
	replacement := after[name]
	if replacement == 0 || replacement == number || uniqueAlias(after, replacement) != name {
		return 0
	}
	from := uniqueAlias(middle, replacement)
	if from == "" || from == name {
		return 0
	}
	for _, names := range images[1:] {
		if uniqueAlias(names, number) != name || uniqueAlias(names, replacement) != from {
			return 0
		}
	}
	expected := maps.Clone(middle)
	delete(expected, from)
	expected[name] = replacement
	if !maps.Equal(expected, after) {
		return 0
	}
	return replacement
}

func linkedCreation(h []inode) ([]inode, uint64) {
	if len(h) < 3 {
		return h, 0
	}
	init := h[len(h)-1]
	if init.attributeCount != 0 || init.attr != nil || init.coreOnly {
		return h, 0
	}
	return beforeAllocation(h)
}

// An allocated slot may reserve a separate attribute area with no
// attributes. Never borrow bytes from it or accept a non-empty tail.
func emptyRetirementAttr(a *attributeFork) bool {
	return a == nil || (a.format == extents && a.count == 0 && len(a.raw) > 0 && len(bytes.Trim(a.raw, "\x00")) == 0)
}

func (s *scanner) liveReplacement(ctx context.Context, l f.Link, n, first uint64) (string, error) {
	links := s.links[n]
	if len(links) != 1 || links[0].Visibility != f.Visible || !links[0].Proven || links[0].Parent != l.Parent || links[0].Path != l.Path || links[0].Original != l.Original {
		return "", nil
	}
	return s.replacementInode(ctx, n, first, l.Change.Changed)
}

func (s *scanner) replacementInode(ctx context.Context, n, first, changed uint64) (string, error) {
	history, _ := linkedCreation(s.hist[n])
	if !s.d.allocated(n) || len(history) != 2 || history[0].lsn != changed || history[1].lsn != first {
		return "", nil
	}
	live, e := s.d.inodeAt(ctx, n)
	if e != nil {
		if isolated(e) {
			return "", nil
		}
		return "", e
	}
	if live.gen == 0 || live.birth == 0 || live.lsn != history[0].lsn || live.count != 1 || live.size <= 0 || len(live.body) < 16 || live.forkBlocks == 0 || !emptyRetirementAttr(live.attr) {
		return "", nil
	}
	for _, v := range history {
		if !v.releaseMapped || v.coreOnly || len(v.body) != 16 || v.forkBlocks != live.forkBlocks || v.attr != nil {
			return "", nil
		}
	}
	for _, v := range []inode{history[0], history[1], live} {
		if v.number != n || v.mode != regular || v.format != extents || v.gen != live.gen || v.birth != live.birth || v.links != 1 || v.size != live.size || v.realtime || v.count != 1 || v.attributeCount != 0 || len(v.body) < 16 || !bytes.Equal(v.body[:16], live.body[:16]) {
			return "", nil
		}
	}
	return "empty physical fork, two observations of both names and same-commit replacement by the verified live file", nil
}
