package xfs

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

// This evidence is collected before presentation. It can never
// contribute a physical extent or establish a path for the retired file.
type leafRetirement struct {
	parent                    uint64
	initial                   string
	before, changed, unlinked uint64
	twoLinks                  bool
	swap                      *leafSwap
}

type leafSwap struct {
	parent, replacement uint64
	target, source      string
	fromCompact         bool
}

type leafImage struct {
	stamp uint64
	first map[string]uint64
	slots map[uint32]uint32
}

// The first page is always logged. The second may be absent. Compare
// every second-page index position with the live directory as a veto.
// Do not fill in any historical name or identity from a missing page.
func firstPage(live, visible []entry, slots map[uint32]uint32, size int64) map[string]uint64 {
	if slots[directoryHash(".")] != 8 || slots[directoryHash("..")] != 10 {
		return nil
	}
	second := map[string]uint64{}
	for _, r := range live {
		if int64(r.slot)*8 < size {
			continue
		}
		if slots[directoryHash(r.name)] != r.slot {
			return nil
		}
		second[r.name] = r.number
	}
	first := map[string]uint64{}
	for _, r := range visible {
		if r.kind != 1 || r.number == 0 || r.name == "" {
			return nil
		}
		idx := slots[directoryHash(r.name)]
		if idx < 12 {
			return nil
		}
		if int64(idx)*8 >= size {
			if second[r.name] != r.number {
				return nil
			}
			continue
		}
		if first[r.name] != 0 {
			return nil
		}
		first[r.name] = r.number
	}
	if len(first)+len(second)+2 != len(slots) {
		return nil
	}
	return first
}

// Report only actual additional entries. Every surviving entry must
// preserve its name, number and exact index position.
func additions(current, old leafImage) []entry {
	if old.first == nil || current.first == nil || len(old.first) <= len(current.first) || len(old.first) > len(current.first)+2 {
		return nil
	}
	var extra []entry
	for name, id := range old.first {
		hash := directoryHash(name)
		if current.first[name] == 0 {
			if current.slots[hash] != 0 {
				return nil
			}
			extra = append(extra, entry{number: id, kind: 1, name: name})
		} else if current.first[name] != id || current.slots[hash] != old.slots[hash] {
			return nil
		}
	}
	if len(extra)+len(current.first) != len(old.first) {
		return nil
	}
	return extra
}

func terminalLeafChange(frames []leafImage) (entry, leafRetirement) {
	var none entry
	if len(frames) < 3 {
		return none, leafRetirement{}
	}
	end, middle, start := frames[0], frames[1], frames[2]
	after, before := additions(end, middle), additions(end, start)
	if len(after) != 1 || len(before) == 0 {
		return none, leafRetirement{}
	}
	last := after[0]
	for _, r := range before {
		if r.number != last.number {
			return none, leafRetirement{}
		}
	}
	w := leafRetirement{before: start.stamp, changed: middle.stamp, unlinked: end.stamp}
	if len(before) == 1 {
		if before[0].name == last.name || directoryHash(before[0].name) == directoryHash(last.name) {
			return none, leafRetirement{}
		}
		return before[0], w
	}
	hash := directoryHash(last.name)
	if start.first[last.name] != last.number || middle.slots[hash] != start.slots[hash] {
		return none, leafRetirement{}
	}
	w.twoLinks = true
	return last, w
}

// A replacement must preserve the target slot. Its earlier name goes
// away in that very commit and all other first-page entries stand still.
// Two or more consecutive observations must contain both older names.
func replacedLeaf(parent uint64, live map[string]uint64, frames []leafImage) (entry, leafRetirement) {
	var none entry
	if len(frames) < 3 {
		return none, leafRetirement{}
	}
	after, before := frames[0], frames[1]
	if after.first == nil || before.first == nil || len(before.first) != len(after.first)+1 {
		return none, leafRetirement{}
	}
	var target, source string
	for name, id := range before.first {
		n := after.first[name]
		if n == 0 {
			if source != "" || after.slots[directoryHash(name)] != 0 {
				return none, leafRetirement{}
			}
			source = name
			continue
		}
		if before.slots[directoryHash(name)] != after.slots[directoryHash(name)] {
			return none, leafRetirement{}
		}
		if n != id {
			if target != "" {
				return none, leafRetirement{}
			}
			target = name
		}
	}
	old, newID := before.first[target], after.first[target]
	if source == "" || target == "" || before.first[source] != newID || uniqueAlias(live, newID) != target ||
		uniqueAlias(after.first, newID) != target || uniqueAlias(before.first, old) != target || uniqueAlias(before.first, newID) != source {
		return none, leafRetirement{}
	}
	oldest := before
	for _, v := range frames[2:] {
		if uniqueAlias(v.first, old) != target || uniqueAlias(v.first, newID) != source ||
			v.slots[directoryHash(target)] != before.slots[directoryHash(target)] || v.slots[directoryHash(source)] != before.slots[directoryHash(source)] {
			break
		}
		oldest = v
	}
	if oldest.stamp == before.stamp {
		return none, leafRetirement{}
	}
	return entry{number: old, name: target, kind: 1}, leafRetirement{before: oldest.stamp, changed: before.stamp, unlinked: after.stamp, swap: &leafSwap{parent: parent, replacement: newID, target: target, source: source}}
}

func (s *scanner) recordLeafRetirement(ctx context.Context, in inode, rows []entry, prefix names.Path) error {
	d := s.d
	if s.methods == withoutLog || (!d.aliasRelease && !d.wideRelease) || !d.reflink || !d.ftype ||
		d.v4 || d.external || d.secondary || d.detached() || d.activeTail != 0 || !d.cleanEndpoint ||
		d.leafLimit || len(d.leafPages) == 0 || d.dirBlock != 4096 ||
		in.realtime || in.gen == 0 || in.birth == 0 || in.links != 2 || in.size != 2*d.dirBlock {
		return nil
	}
	h := s.hist[in.number]
	if len(h) < 3 || len(h) > 256 || h[0].lsn != in.lsn {
		return nil
	}
	live := retirementNames(rows, in.number, d.root)
	if len(live) == 0 {
		return nil
	}
	hashes := map[uint32]bool{directoryHash("."): true, directoryHash(".."): true}
	for _, r := range rows {
		hash := directoryHash(r.name)
		if hashes[hash] || !d.allocated(r.number) {
			return nil
		}
		hashes[hash] = true
	}
	pages, leaf, e := d.leafPositions(ctx, in)
	if e != nil {
		return e
	}
	var images []leafImage
	for i, v := range h[:min(16, len(h))] {
		if v.lsn>>32 != 1 || v.lsn >= d.logHead || i > 0 && v.lsn >= h[i-1].lsn ||
			v.number != in.number || v.mode != directory || v.links != in.links || v.gen != in.gen || v.birth != in.birth || v.realtime || v.size != in.size {
			break
		}
		if _, ok := aliasCommit(h, v.lsn); !ok {
			break
		}
		p, b, e := d.leafPositions(ctx, v)
		if e != nil && !isolated(e) {
			return e
		}
		if e != nil || b != leaf || !slices.Equal(p, pages) {
			break
		}
		frame := leafImage{stamp: v.lsn, slots: make(map[uint32]uint32, len(rows)+4)}
		visible, e := d.leafNames(ctx, v, d.root, p, b, frame.slots)
		if e != nil && !isolated(e) {
			return e
		}
		if e == nil {
			frame.first = firstPage(rows, visible, frame.slots, d.dirBlock)
		}
		images = append(images, frame)
	}
	if len(images) < 3 {
		return nil
	}
	compact, e := s.leafOrigins(ctx, in, prefix, h, images)
	if e != nil && !isolated(e) {
		return e
	}
	remember := func(r entry, w leafRetirement) {
		if r.number == 0 || r.number == in.number || r.number == d.root || d.allocated(r.number) || !s.linkedBeforeRetirement(r, w.before, w.unlinked) {
			return
		}
		w.parent, w.initial = in.number, r.name
		if x := w.swap; x != nil {
			first := images[len(images)-1]
			x.fromCompact = w.before == first.stamp && uniqueAlias(compact, r.number) == x.target &&
				uniqueAlias(compact, x.replacement) == x.source && uniqueAlias(first.first, x.replacement) == x.source
		}
		if s.leafChanges == nil {
			s.leafChanges = make(map[uint64]leafRetirement)
		}
		if _, duplicate := s.leafChanges[r.number]; duplicate {
			w = leafRetirement{}
		}
		s.leafChanges[r.number] = w
	}
	// Only the last rename or pair of unlinks uses the terminal image.
	// Replacement has an independent check of the surviving live file.
	if sameFirstPage(rows, images[0], d.dirBlock) {
		remember(terminalLeafChange(images))
	}
	for i := 0; i+2 < len(images); i++ {
		remember(replacedLeaf(in.number, live, images[i:]))
	}
	return ctx.Err()
}

func sameFirstPage(rows []entry, v leafImage, size int64) bool {
	if v.first == nil {
		return false
	}
	var n int
	for _, r := range rows {
		if int64(r.slot)*8 >= size {
			continue
		}
		if v.first[r.name] != r.number || v.slots[directoryHash(r.name)] != r.slot {
			return false
		}
		n++
	}
	return len(v.first) == n
}

// Called only after aliasChain checked every file image. The caller
// still checks the full physical claims and free-space transition.
func (w leafRetirement) proof(now inode, h []inode) string {
	if w.swap != nil || len(h) < 5 || len(now.body) < 16 || len(bytes.TrimRight(now.body, "\x00")) != 0 ||
		w.before == 0 || w.before < h[4].lsn || w.before >= w.changed || w.changed != h[3].lsn || w.unlinked != h[2].lsn || w.unlinked <= w.changed {
		return ""
	}
	if w.twoLinks {
		if h[4].links != 2 || w.before != h[4].lsn {
			return ""
		}
		return fmt.Sprintf("empty physical fork, leaf1 two hard links at %016x, one link at %016x and unlink %016x", w.before, w.changed, w.unlinked)
	}
	if len(h) != 5 || h[4].links != 1 {
		return ""
	}
	return fmt.Sprintf("empty physical fork, leaf1 directory observations at %016x, rename %016x and unlink %016x", w.before, w.changed, w.unlinked)
}

func (s *scanner) leafProof(ctx context.Context, now inode, h []inode) (string, error) {
	w := s.leafChanges[now.number]
	x := w.swap
	if len(s.links[now.number]) != 0 {
		origin, ok := s.leafOriginFor(now.number, h, w)
		if !ok {
			return "", nil
		}
		if x != nil {
			if !x.fromCompact || w.before != origin.expanded {
				return "", nil
			}
			w.before = origin.compact
		}
	}
	if x == nil {
		return w.proof(now, h), nil
	}
	if len(h) != 4 || len(now.body) < 16 || len(bytes.TrimRight(now.body, "\x00")) != 0 || w.before != h[3].lsn || w.before >= w.changed || w.changed >= w.unlinked || w.unlinked != h[2].lsn {
		return "", nil
	}
	links := s.links[x.replacement]
	if len(links) != 1 || links[0].Visibility != f.Visible || !links[0].Proven || links[0].Parent != strconv.FormatUint(x.parent, 10) || links[0].Original.Encoding != "" || path.Base(links[0].Path) != x.target {
		return "", nil
	}
	rule, e := s.replacementInode(ctx, x.replacement, w.before, w.unlinked)
	if e != nil || rule == "" {
		return "", e
	}
	return fmt.Sprintf("%s, leaf1 pair at %016x through %016x, replacement %016x", rule, w.before, w.changed, w.unlinked), nil
}
