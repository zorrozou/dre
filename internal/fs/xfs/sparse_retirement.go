package xfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Consider only the linked version immediately before final unlink.
// A mapped file needs two complete, equal extent lists. A wholly
// sparse file may lose its last link and length in a single commit.
// In that case the preceding linked inode must explicitly declare
// zero blocks, zero extent records and a positive logical size.
type sparseRelease struct {
	linked        inode
	unlink, clear uint64
	paired        bool
}

func sparseSequence(now inode, h []inode, head uint64) (sparseRelease, bool) {
	var none sparseRelease
	if len(h) < 3 || len(h) > 17 || now.number == 0 || now.gen == 0 || now.birth == 0 || now.lsn == 0 || now.lsn >= head ||
		now.mode != 0 || now.format != extents || now.links != 0 || now.count != 0 || now.size != 0 ||
		now.forkBlocks != 0 || now.realtime || now.attributeCount != 0 || len(now.body) != 336 {
		return none, false
	}
	z := h[0]
	if !z.releaseMapped || z.coreOnly || z.linkedCore || z.format != extents || z.attributeCount != 0 ||
		z.forkBlocks != 0 || z.realtime || z.size != 0 || z.count != 0 || len(z.body) != 0 {
		return none, false
	}
	i := 1
	ordinary := func(j int) bool {
		v := h[j]
		return v.number == now.number && v.gen != 0 && v.gen+1 == now.gen && v.birth == now.birth && v.lsn != 0 && v.lsn < h[j-1].lsn &&
			v.mode == regular && v.format == extents && !v.realtime && v.attributeCount == 0 &&
			v.releaseMapped && !v.coreOnly && !v.linkedCore && v.count <= 21 && len(v.body) == int(v.count)*16
	}
	for i < len(h) && h[i].size == 0 {
		if i > 4 || !ordinary(i) || h[i].links != 0 || h[i].count != 0 || h[i].forkBlocks != 0 {
			return none, false
		}
		i++
	}
	if i < 2 || i == len(h) || !ordinary(i) {
		return none, false
	}
	proof := sparseRelease{clear: h[i-1].lsn, unlink: h[i-1].lsn}
	if h[i].links == 0 {
		if i+1 >= len(h) || !ordinary(i+1) || h[i].size != h[i+1].size || h[i].count != h[i+1].count ||
			h[i].forkBlocks != h[i+1].forkBlocks || !bytes.Equal(h[i].body, h[i+1].body) {
			return none, false
		}
		proof.paired = true
		proof.unlink = h[i].lsn
		i++
	}
	a := h[i]
	if a.size <= 0 || a.links != 1 || a.count > 0 && !proof.paired || a.count == 0 && a.forkBlocks != 0 ||
		a.count > a.forkBlocks || followsUnlinkedData(a, h[i+1:]) {
		return none, false
	}
	if _, ok := previous(now, []inode{z, a}); !ok {
		return none, false
	}
	// A cleared slot may still contain the complete old fork, but
	// must not carry a different or an additional extent.
	if len(bytes.TrimRight(now.body, "\x00")) != 0 && (!bytes.Equal(now.body[:len(a.body)], a.body) ||
		len(bytes.TrimRight(now.body[len(a.body):], "\x00")) != 0) {
		return none, false
	}
	proof.linked = a
	return proof, true
}

func (s *scanner) sparseNameGone(ctx context.Context, number, order uint64, expectUnlink bool) (bool, error) {
	links := s.links[number]
	if len(links) != 1 {
		return false, nil
	}
	l := links[0]
	c := l.Change
	parent, err := strconv.ParseUint(l.Parent, 10, 64)
	if err != nil || parent == 0 || !s.d.allocated(parent) || l.Path == "" || l.Proven || l.Visibility != f.Deleted ||
		l.Original.Encoding != "" || c.Timeline != "xlog" || (expectUnlink && c.Kind != f.LastUnlink || !expectUnlink && c.Kind != f.AliasRemoved) || c.Observed == 0 ||
		c.Observed >= order || c.Changed != order {
		return false, nil
	}
	// Re-read both historical names from the exact logged directories,
	// accepting the same validated short and single-block formats.
	dir1, before, e := s.retirementImage(ctx, parent, c.Observed)
	if e != nil || len(before) == 0 {
		return false, e
	}
	dir2, after, e := s.retirementImage(ctx, parent, c.Changed)
	if e != nil || after == nil || len(after)+1 != len(before) || dir1.gen != dir2.gen || dir1.birth != dir2.birth {
		return false, e
	}
	leaf := l.Path[strings.LastIndexByte(l.Path, '/')+1:]
	if before[leaf] != number || after[leaf] != 0 {
		return false, nil
	}
	for name, n := range after {
		if before[name] != n || n == number {
			return false, nil
		}
	}
	return true, nil
}

// An earlier owner may have truncated its file, leaving the block
// available for use by this file. A lower timestamp on its own is not
// enough. The next logged state of that owner must already have an
// empty allocation before the sparse file's complete linked image.
func earlierSparseRelease(h []inode, claim u.Observation, before uint64) bool {
	if !claim.Confirmed || claim.At.Timeline != "xlog" || claim.Kind != u.Claimed || claim.At.Order == 0 ||
		claim.At.Order >= before || len(h) < 2 || len(h) > 128 {
		return false
	}
	for i := 1; i < len(h); i++ {
		src, next := h[i], h[i-1]
		if src.lsn != claim.At.Order {
			continue
		}
		if i+1 < len(h) && h[i+1].lsn >= src.lsn || i > 1 && h[i-2].lsn <= next.lsn {
			return false
		}
		if next.lsn <= src.lsn || next.lsn >= before || src.number == 0 || src.gen == 0 || src.birth == 0 ||
			owner(src) != claim.Owner || src.links != 1 || src.size <= 0 || src.count == 0 || src.count > 21 ||
			src.forkBlocks < src.count || len(src.body) != int(src.count)*16 {
			return false
		}
		for _, r := range []inode{src, next} {
			if r.number != src.number || r.gen != src.gen || r.birth != src.birth || r.links != 1 ||
				r.mode != regular || r.format != extents || r.realtime || r.attributeCount != 0 ||
				!r.releaseMapped || r.coreOnly || r.linkedCore {
				return false
			}
		}
		return next.size == 0 && next.count == 0 && next.forkBlocks == 0 && len(next.body) == 0
	}
	return false
}

// Each recorded data extent must have exactly the linked and unlinked
// claims from that point on. An unresolved overlap or unknown allocation blocks
// this interpretation. Do not turn an unproved data extent into a hole.
func (s *scanner) sparseClaims(ctx context.Context, v sparseRelease, area f.Span) error {
	var mask uint8
	who := owner(v.linked)
	e := s.usage.Visit(ctx, s.d.m.View.Descriptor(), area, func(_ int, r u.Observation) error {
		if !r.Confirmed || r.At.Timeline != "xlog" || r.Kind != u.Claimed {
			return f.ErrGap
		}
		if r.At.Order < v.linked.lsn {
			id, _, present := strings.Cut(r.Owner, "/")
			no, err := strconv.ParseUint(id, 10, 64)
			if !present || err != nil || no == v.linked.number || !earlierSparseRelease(s.hist[no], r, v.linked.lsn) {
				return f.ErrGap
			}
			return nil
		}
		if r.Owner != who || r.Span != area {
			return f.ErrGap
		}
		switch {
		case r.At.Order == v.linked.lsn && mask&1 == 0:
			mask |= 1
		case r.At.Order == v.unlink && mask&2 == 0:
			mask |= 2
		default:
			return f.ErrGap
		}
		return nil
	})
	if e == nil && mask != 3 {
		return f.ErrGap
	}
	return e
}

func (s *scanner) sparseRetirement(ctx context.Context, now inode, h []inode) (inode, *f.Finding, error) {
	var none inode
	d := s.d
	if !d.canCheckRetirement() || s.usage == nil {
		return none, nil, nil
	}
	if e := ctx.Err(); e != nil {
		return none, nil, e
	}
	v, ok := sparseSequence(now, h, d.logHead)
	if !ok {
		return none, nil, nil
	}
	if valid, err := s.sparseNameGone(ctx, v.linked.number, v.unlink, true); err != nil || !valid {
		return none, nil, err
	}
	reject := func(e error) (inode, *f.Finding, error) {
		if isolated(e) {
			e = nil
		}
		return none, nil, e
	}
	a := v.linked
	ext, e := d.fork(ctx, a)
	if e != nil {
		return reject(e)
	}
	var blocks uint64
	for _, x := range ext {
		if x.unwritten || x.logical+x.length > (a.size-1)/d.block+1 {
			return none, nil, nil
		}
		area := f.Span{Offset: x.physical * d.block, Length: x.length * d.block}
		if e = s.sparseClaims(ctx, v, area); e != nil {
			return reject(e)
		}
		blocks += uint64(x.length)
	}
	if blocks != a.forkBlocks {
		return none, nil, nil
	}
	runs, e := d.mapping(ctx, a, true)
	if e != nil {
		return reject(e)
	}
	var zeros int64
	for _, r := range runs {
		switch r.State {
		case f.Zero:
			zeros += r.Length
		case f.Data:
		default:
			return none, nil, nil
		}
	}
	if zeros == 0 {
		return none, nil, nil
	}
	evidence := "linked empty extent list"
	if v.paired {
		evidence = "matching linked and unlinked extent lists"
	}
	return a, &f.Finding{Check: "XFS sparse retirement", Result: "corroborated", Reason: fmt.Sprintf("%s, %d sparse bytes from logical size %d at %016x, last name removed %016x, first clear %016x, retirement %016x, unobserved overwrites remain possible", evidence, zeros, a.size, a.lsn, v.unlink, v.clear, now.lsn)}, nil
}
