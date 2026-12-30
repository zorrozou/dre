package xfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A fully cleared fork and historical names alone cannot locate data.
// For a narrowly bounded final retirement, the AGI can independently
// record the transition onto and off the unlinked list. Keep only the
// newest eight writes per group, in reverse chronological order.
type bucketImage struct {
	at, dir uint64
	body    []byte
}
type bucketWindow struct {
	rows    [8]bucketImage
	count   int
	invalid bool
}
type bucketLog struct {
	groups  map[uint64]*bucketWindow
	stopped bool
}

const (
	maxBucketGroups = 1024
	agiBufferType   = 7
	unlinkedHead    = 40
	unlinkedEnd     = 296
	nullAGIno       = 0xffffffff
)

// Record every overlap, even a cancellation, short image, changed type,
// or a write starting before the header. Never look through one to an
// older version. The full node journal separately checks order and size.
func (b *bucketLog) observe(d *disk, r logRecord, span f.Span, parts [][]byte) {
	if b.stopped || (!d.aliasRelease && !d.wideRelease) || !d.reflink || d.block <= 0 || d.sector <= 0 || d.agblocks <= 0 {
		return
	}
	stride := d.agblocks * d.block
	if stride < 3*d.sector || span.Length > stride-3*d.sector {
		b.stopped = true
		b.groups = nil
		return
	}
	ag := span.Offset / stride
	start := ag*stride + 2*d.sector
	if span.Offset >= start+d.sector {
		ag++
		start += stride
	}
	if ag >= d.ags || span.Offset+span.Length <= start {
		return
	}

	if b.groups == nil {
		b.groups = make(map[uint64]*bucketWindow)
	}
	w := b.groups[uint64(ag)]
	if w == nil {
		if len(b.groups) >= maxBucketGroups {
			b.stopped = true
			b.groups = nil
			return
		}
		w = &bucketWindow{}
		b.groups[uint64(ag)] = w
	}
	if w.invalid {
		return
	}
	if w.count > 0 && w.rows[w.count-1].at <= r.lsn {
		w.invalid = true
		return
	}
	if w.count == len(w.rows) {
		return
	}
	p, ok := logPrefix(parts)
	if !ok || p.start != start || p.length != d.sector || le.Uint16(parts[0][4:]) != agiBufferType<<11 {
		w.invalid = true
		return
	}
	// The bucket array ends at byte 296. Do not retain the parent
	// backing record, which can be much larger than this prefix.
	v := bucketImage{at: r.lsn, body: bytes.Clone(p.body[:min(unlinkedEnd, len(p.body))])}
	for _, in := range r.inodes {
		if in.mode == directory {
			// A transaction can update multiple directories. It is not
			// a unique directory witness for an unlink, but this does
			// not invalidate chronologically later AGI states.
			if v.dir != 0 || in.number == 0 {
				v.dir = ^uint64(0)
				break
			}
			v.dir = in.number
		}
	}
	w.rows[w.count] = v
	w.count++
}

// For every observed head change in another bucket, the same group
// must contain a committed regular file and its later retirement. This
// does not grant any access to that file's contents.
func (s *scanner) otherHead(ag uint64, rel uint32, at uint64, insert bool) bool {
	bits := s.d.agbits + s.d.inobits
	if rel == 0 || rel == nullAGIno || uint64(rel) >= 1<<bits {
		return false
	}
	n := ag<<bits | uint64(rel)
	if valid, free := s.d.slot(n); !valid || !free {
		return false
	}
	h := s.hist[n]
	if len(h) < 2 || len(h) > 32 {
		return false
	}
	end := h[0]
	if end.number != n || end.mode != 0 || end.links != 0 || end.birth == 0 || end.gen == 0 ||
		end.size != 0 || end.count != 0 || !end.releaseMapped || end.realtime ||
		end.lsn >= s.d.logHead || end.lsn>>32 != 1 || h[1].lsn >= end.lsn {
		return false
	}
	v := h[1]
	if insert {
		var ok bool
		v, ok = aliasCommit(h, at)
		if !ok || v.lsn >= end.lsn || v.size <= 0 || v.count == 0 {
			return false
		}
	} else if end.lsn != at {
		return false
	}
	return v.number == n && v.links == 0 && v.mode == regular && !v.realtime && v.releaseMapped &&
		!v.coreOnly && v.gen != 0 && v.gen+1 == end.gen && v.birth == end.birth
}

type checkOtherHead func(rel uint32, at uint64, insert bool) bool

// The kernel may retire another inode in the same commit that places
// this one on the unlinked list. Check changed heads individually. The
// count of returned slots must exactly explain the free-count delta.
func bucketStep(past, next bucketImage, target uint32, other checkOtherHead) bool {
	if past.at >= next.at || len(past.body) < 40 || len(next.body) < 40 {
		return false
	}
	free := uint64(u32(past.body, 28))
	for p := unlinkedHead; p < max(len(past.body), len(next.body)); p += 4 {
		// No truncated value is a zero. A bucket available in only one
		// prefix cannot establish a transition.
		if p+4 > len(past.body) || p+4 > len(next.body) {
			longer := past.body
			if len(next.body) > len(longer) {
				longer = next.body
			}
			if p+4 > len(longer) || u32(longer, p) != nullAGIno {
				return false
			}
			continue
		}
		old, now := u32(past.body, p), u32(next.body, p)
		if old == now {
			continue
		}
		if old != nullAGIno && now != nullAGIno {
			return false
		}
		rel := now
		if old != nullAGIno {
			rel = old
			free++
		}
		if p != unlinkedHead+int(rel%64)*4 || rel == 0 {
			return false
		}
		if rel != target && (other == nil || !other(rel, next.at, old == nullAGIno)) {
			return false
		}
	}
	return free == uint64(u32(next.body, 28))
}

func (w *bucketWindow) inserted(stamp uint64) int {
	if w == nil || w.invalid || w.count < 3 || w.count > len(w.rows) {
		return -1
	}
	for i := 1; i < w.count-1; i++ {
		if w.rows[i].at == stamp {
			return i
		}
	}
	return -1
}

// Require a covered empty head, a committed insertion, and a final
// removal with an observed increase of the free count. Check every
// intervening write up to the current AGI, including later retirements.
func (w *bucketWindow) confirms(live []byte, rel uint32, end, unlink, first uint64, other checkOtherHead) bool {
	i := w.inserted(unlink)
	if i < 0 || len(live) < 328 || rel == 0 || rel == nullAGIno ||
		first == 0 || first >= unlink || unlink >= end || u64(live, 320) != w.rows[0].at ||
		w.rows[i+1].at < first || u32(live, 28) == 0 || u32(live, 28) > u32(live, 16) {
		return false
	}
	for off := unlinkedHead; off < unlinkedEnd; off += 4 {
		if u32(live, off) != nullAGIno {
			return false
		}
	}
	k := unlinkedHead + int(rel%64)*4
	ended := false
	for j, v := range w.rows[:i+2] {
		data := v.body
		if len(data) < k+4 || len(data) > unlinkedEnd || !bytes.Equal(data[:28], live[:28]) ||
			!bytes.Equal(data[32:40], live[32:40]) || u32(data, 28) > u32(live, 28) {
			return false
		}
		if j == 0 && !bytes.Equal(data, live[:len(data)]) {
			return false
		}
		want := uint32(nullAGIno)
		if v.at == end {
			ended = true
		}
		if v.at >= unlink && v.at < end {
			want = rel
		}
		if u32(data, k) != want {
			return false
		}
		if j > 0 && !bucketStep(v, w.rows[j-1], rel, other) {
			return false
		}
	}
	return ended
}

// Limit the new proof to the matching commits of an unchanged node
// directory layout. Do not consume any of the historical name hints or
// infer the file's path from a transaction shared with a directory.
func (s *scanner) nodeRetirement(ctx context.Context, now inode, h []inode) (string, error) {
	d := s.d
	j := &d.nodeLog
	if (len(h) != 4 && len(h) != 5) || len(h) == 5 && h[4].links != 1 || h[0].lsn != now.lsn || now.lsn>>32 != 1 ||
		len(now.body) != 336 || now.attr != nil || len(bytes.TrimRight(now.body, "\x00")) != 0 ||
		!d.reflink || d.v4 || d.external || d.secondary || d.detached() || d.parents || d.needsRepair ||
		!d.ftype || !j.complete || j.invalid || j.buckets.stopped || d.agbits+d.inobits > 32 {
		return "", nil
	}
	bits := d.agbits + d.inobits
	ag := now.number >> bits
	rel := uint32(now.number & ((1 << bits) - 1))
	w := j.buckets.groups[ag]
	idx := w.inserted(h[2].lsn)
	if ag >= uint64(d.ags) || idx < 0 || w.rows[0].dir != 0 || w.rows[idx+1].at >= h[2].lsn {
		return "", nil
	}
	dir := w.rows[idx].dir
	if dir == 0 || dir == ^uint64(0) || dir == d.root || !d.allocated(dir) {
		return "", nil
	}
	if valid, free := d.slot(now.number); !valid || !free {
		return "", nil
	}
	for _, l := range s.links[now.number] {
		if l.Proven || l.Visibility != f.Deleted || l.Change.Kind != "" || l.Parent != strconv.FormatUint(dir, 10) {
			return "", nil
		}
	}
	chain := s.hist[dir]
	if len(chain) < 2 || len(chain) > 32 {
		return "", nil
	}
	i := 0
	for i < len(chain) && chain[i].lsn > h[2].lsn {
		i++
	}
	if i+1 >= len(chain) || chain[i].lsn != h[2].lsn || chain[i+1].lsn < h[len(h)-1].lsn ||
		len(h) == 5 && chain[i+1].lsn != h[3].lsn {
		return "", nil
	}
	a := chain[0]
	if a.gen == 0 || a.birth == 0 || a.links == 0 || len(a.body) == 0 || len(a.body) != 16*int(a.count) {
		return "", nil
	}
	for _, v := range chain[:i+2] {
		if _, ok := aliasCommit(chain, v.lsn); !ok || v.number != dir || v.mode != directory ||
			v.realtime || v.format != extents || !v.releaseMapped || v.coreOnly ||
			v.links != a.links || v.gen != a.gen || v.birth != a.birth || v.count != a.count ||
			v.size != a.size || v.forkBlocks != a.forkBlocks || !bytes.Equal(a.body, v.body) {
			return "", nil
		}
	}
	if _, err := d.nodeLayout(ctx, a); err != nil {
		return "", err
	}
	current, err := d.inodeAt(ctx, dir)
	if err != nil {
		return "", err
	}
	if current.mode != directory || current.format != extents || current.links != a.links || current.lsn != a.lsn ||
		current.realtime || current.gen != a.gen || current.birth != a.birth || current.size != a.size ||
		current.count != a.count || len(current.body) < len(a.body) || !bytes.Equal(current.body[:len(a.body)], a.body) {
		return "", nil
	}
	live, err := d.header(ctx, int64(ag), false)
	if err != nil {
		return "", err
	}
	other := func(rel uint32, at uint64, insert bool) bool { return s.otherHead(ag, rel, at, insert) }
	if !w.confirms(live, rel, now.lsn, h[2].lsn, h[len(h)-1].lsn, other) {
		return "", nil
	}
	return fmt.Sprintf("empty physical fork, AG %d unlinked bucket %d empty at %016x, inode %d at %016x, empty again at %016x, free-count changes verified, directory names not used", ag, rel%64, w.rows[idx+1].at, rel, h[2].lsn, now.lsn), nil
}
