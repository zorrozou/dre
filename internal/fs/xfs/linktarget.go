package xfs

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	symbolicLink  = 0xa000
	linkHeader    = 56
	maxLinkLength = 1023
)

// A symbolic link is recovered only as the bytes of its target string.
// Never interpret those bytes as a path, even for evidence or display.
func (s *scanner) targetValues(ctx context.Context, n uint64) ([]f.Object, error) {
	d := s.d
	if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) || !d.allocated(n) {
		return nil, nil
	}
	in, e := d.inodeAt(ctx, n)
	if e != nil {
		return nil, e
	}
	if in.mode != symbolicLink || in.links == 0 {
		return nil, nil
	}
	if !d.streamHome(n) {
		return nil, f.ErrGap
	}
	runs, e := d.targetRuns(ctx, in)
	if e != nil {
		return nil, e
	}
	k := f.Key{Volume: d.id, Object: strconv.FormatUint(n, 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Stream: "symlink.target"}
	obj := f.Object{Key: k, Status: f.Live, Size: in.size, Runs: runs}
	for _, path := range s.links[n] {
		if path.Visibility == f.Visible && path.Proven {
			obj.Links = append(obj.Links, path)
		}
	}
	if uint64(len(obj.Links)) > uint64(in.links) {
		return nil, f.ErrCorrupt
	}
	var missing int64
	for _, r := range runs {
		if r.State == f.Missing {
			missing += r.Length
		}
	}
	why := "inline, checked current V5 inode identity, allocation and CRC"
	if in.format == extents {
		why = "external, checked XSLM identity, length, CRC and space for each readable extent"
		if d.rmap {
			why += ", reverse mapping required"
		} else {
			why += ", no reverse mapping tree"
		}
	}
	finding := f.Finding{Check: "XFS symlink target", Result: "corroborated", Reason: fmt.Sprintf("inode %d generation %d, %s, returned as uninterpreted bytes", n, in.gen, why)}
	if missing > 0 {
		finding.Result = "incomplete"
		finding.Reason += fmt.Sprintf(", %d unverified bytes withheld", missing)
	}
	obj.Evidence = []f.Finding{finding}
	if d.parents {
		if e := s.confirmParentLinks(ctx, in, &obj); e != nil {
			return nil, e
		}
	}
	return []f.Object{obj}, nil
}

func (d *disk) targetRuns(ctx context.Context, in inode) ([]f.Run, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if in.mode != symbolicLink || in.realtime || in.size < 1 || in.size > maxLinkLength {
		return nil, f.ErrCorrupt
	}
	if in.format == local {
		if in.count != 0 || in.size > int64(len(in.body)) || bytes.IndexByte(in.body[:in.size], 0) >= 0 {
			return nil, f.ErrCorrupt
		}
		pos, e := d.inodeOffset(in.number)
		if e != nil {
			return nil, e
		}
		return []f.Run{{Span: f.Span{Length: in.size}, State: f.Data, Member: d.m.ID, Physical: pos + 176}}, nil
	}
	if in.format != extents || in.count == 0 || in.count > 3 || d.block < 512 {
		return nil, f.ErrGap
	}
	required := (in.size-1)/(d.block-linkHeader) + 1
	spans, e := d.fork(ctx, in)
	if e != nil {
		return nil, e
	}
	var logical, offset int64
	var out []f.Run
	seen := make(map[int64]bool)
	for _, r := range spans {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if r.logical != logical || r.length > required-logical || r.unwritten || offset >= in.size {
			return nil, f.ErrCorrupt
		}
		valid := true
		for i := int64(0); i < r.length; i++ {
			at := r.physical + i
			if seen[at] {
				return nil, f.ErrCorrupt
			}
			seen[at] = true
			if !d.targetBlock(in.number, logical+i, at) {
				valid = false
			}
		}
		// XSLM wraps the entire contiguous mapping. Even on a two-block
		// extent only its first 56 bytes are the header.
		size := min(in.size-offset, r.length*d.block-linkHeader)
		w := f.Span{Offset: offset, Length: size}
		pos := r.physical * d.block
		part := f.Run{Span: w, State: f.Missing, Reason: "XFS symlink extent missing or unverified"}
		if valid {
			b, e := d.read(ctx, pos, r.length*d.block)
			if e != nil && !isolated(e) {
				return nil, e
			}
			if e == nil && d.validLinkPage(b, in.number, pos, w) {
				part = f.Run{Span: w, State: f.Data, Member: d.m.ID, Physical: pos + linkHeader}
			}
		}
		out = append(out, part)
		logical += r.length
		offset += size
	}
	if logical != required || offset != in.size {
		return nil, f.ErrCorrupt
	}
	return out, nil
}

func (d *disk) targetBlock(ino uint64, logical, at int64) bool {
	g := &d.groups[at/d.agblocks]
	rel := at % d.agblocks
	if !g.spaceOK || !g.filesOK || g.refUnknown || g.mapUnknown {
		return false
	}
	if free, e := g.unused(rel); e != nil || free {
		return false
	}
	if _, system := g.boundary(rel, rel+1); system {
		return false
	}
	i := sort.Search(len(g.shared), func(i int) bool { return g.shared[i].end > rel })
	if i < len(g.shared) && g.shared[i].first <= rel {
		return false
	}
	if d.rmap && g.owners == nil {
		return false
	}
	_, ok := g.owners.matches(ino, logical, rel, rel+1, false)
	return ok
}

func (d *disk) validLinkPage(b []byte, ino uint64, pos int64, w f.Span) bool {
	if w.Length < 1 || w.Length > maxLinkLength || w.Offset < 0 || w.Offset > maxLinkLength-w.Length || int64(len(b)) < linkHeader+w.Length {
		return false
	}
	lsn := u64(b, 48)
	return string(b[:4]) == "XSLM" && int64(u32(b, 4)) == w.Offset && int64(u32(b, 8)) == w.Length &&
		checked(b, 12) && bytes.Equal(b[16:32], d.meta) && u64(b, 32) == ino && u64(b, 40) == uint64(pos/512) &&
		lsn>>32 != 0 && lsn <= d.logHead && int64(uint32(lsn)) < d.logblocks*(d.block/512) && bytes.IndexByte(b[linkHeader:linkHeader+w.Length], 0) < 0
}
