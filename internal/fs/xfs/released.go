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

// Only retain evidence for the explicit released-chunk pass. Starts
// and lengths below use the data member's 512-byte basic block units.
// The initial ICREATE seed is not a per-file identity. Link each file
// using its own generation, creation stamp and adjacent retirement.
type releaseIndex struct {
	data               *dataRelease
	complete, invalid  bool
	created, cancelled map[uint64]uint64
}

func (d *disk) releasePayload() int64 {
	if d.wideRelease {
		return 4096 - 512
	}
	return 512
}

// The initial userspace mkfs marker has no record checksum. Verify
// this exact envelope independently, without treating it as a commit.
func (d *disk) releasedAnchor(h, b []byte) bool {
	if len(h) != 512 || int64(len(b)) != d.releasePayload() {
		return false
	}
	// In a 4 KiB log sector each additional basic block of the
	// formatting marker consists of the cycle number and zero fill.
	for pos := 512; pos < len(b); pos += 512 {
		if u32(b, pos) != 1 || u32(h, 44+pos/128) != 0 || len(bytes.TrimRight(b[pos+4:pos+512], "\x00")) != 0 {
			return false
		}
	}
	b = b[:512]
	return u64(h, 16) == 1<<32 && u64(h, 24) == 1<<32 && u32(h, 44) == 0xb0c0d0d0 && u32(h, 300) == 1 && bytes.Equal(h[304:320], d.uuid) && u32(h, 320) == 32768 && u32(b, 0) == 1 && u32(b, 4) == 8 && u32(b, 8) == 0xaa200000 && le.Uint16(b[12:]) == 0x556e && bytes.Equal(b[14:], make([]byte, 498))
}

func newReleaseIndex() *releaseIndex {
	return &releaseIndex{created: make(map[uint64]uint64), cancelled: make(map[uint64]uint64)}
}

func (x *releaseIndex) add(m map[uint64]uint64, sector, lsn uint64) error {
	if len(m) >= 1<<16 {
		return f.ErrBudget
	}
	// More than one use of the same range is ambiguous even if the
	// newest matching retirement happens to be intact.
	if _, seen := m[sector]; seen {
		lsn = 0
	}
	m[sector] = lsn
	return nil
}

func (d *disk) releaseItem(b []byte, parts int, lsn uint64) error {
	x := d.releases
	if x == nil || x.invalid {
		return nil
	}
	blocks, align, sectors := int64(8), int64(8), uint64(8)
	if d.narrowAlias() {
		blocks, align, sectors = 32, 16, 2
	}
	switch le.Uint16(b) {
	case 0x123f:
		// Both profiles require full, aligned 64-inode allocations. The
		// first block and the allocation count are in filesystem blocks.
		if parts != 1 || len(b) != 28 || u32(b, 12) != 64 || u32(b, 16) != 512 || int64(u32(b, 20)) != blocks {
			x.invalid = true
			return nil
		}
		a, block := int64(u32(b, 4)), int64(u32(b, 8))
		if a >= d.ags || block < align || block%align != 0 || block > d.agSize(a)-blocks {
			x.invalid = true
			return nil
		}
		return x.add(x.created, uint64(a*d.agblocks+block)*sectors, lsn)
	case 0x123c:
		if len(b) < 6 {
			x.invalid = true
			return nil
		}
		flags := le.Uint16(b[4:])
		if flags&2 == 0 {
			return nil
		}
		if len(b) < 20 || parts != 1 {
			x.invalid = true
			return nil
		}
		n, sector := uint64(le.Uint16(b[6:])), le.Uint64(b[8:])
		if n == 0 || n > uint64(d.blocks)*sectors || sector > uint64(d.blocks)*sectors-n {
			x.invalid = true
			return nil
		}
		// A differently sized cancellation touching either former cluster
		// invalidates the entire pair. Bound per-item work independently of
		// how many cancellations the log declares.
		if n > 64 {
			x.invalid = true
			return nil
		}
		if n != 32 || sector%32 != 0 {
			for at := sector &^ 31; at < sector+n; at += 32 {
				if e := x.add(x.cancelled, at, 0); e != nil {
					return e
				}
			}
			return nil
		}
		if flags != 2 || len(b) != 36 || le.Uint32(b[16:]) != 4 || !bytes.Equal(b[20:], make([]byte, 16)) {
			x.invalid = true
			return nil
		}
		return x.add(x.cancelled, sector, lsn)
	}
	return nil
}

// The log item's home cluster must agree independently of its core.
// A two-region core update records no data mapping. It can constrain
// the allocation timeline, but it cannot prove an extent by itself.
func releaseSlot(header []byte, offset int64, in inode) bool {
	if len(header) != 56 || le.Uint16(header[8:]) != 0 || int(le.Uint16(header[10:])) != len(in.body) ||
		le.Uint32(header[48:]) != 32 || offset < 0 || le.Uint64(header[40:]) != uint64(offset/512)&^31 ||
		uint64(le.Uint32(header[52:])) != uint64(offset)%(32*512) {
		return false
	}
	return true
}

// A linked core update contains no mapping bytes. Record its type
// separately so existing unlink and directory logic cannot use it.
func linkedCoreItem(header []byte, parts int, offset int64, in inode) bool {
	return in.mode == regular && in.links > 0 && in.format == extents && in.size > 0 && in.count == 1 && in.forkBlocks > 0 && len(in.body) == 0 && parts == 2 && releaseSlot(header, offset, in) && le.Uint32(header[4:]) == 1
}

func releasedItem(header []byte, parts int, offset int64, in inode) (mapped, coreOnly bool) {
	if !releaseSlot(header, offset, in) {
		return false, false
	}
	fields := le.Uint32(header[4:])
	size := len(in.body)
	if parts == 2 && fields == 1 && size == 0 {
		if in.count == 0 {
			return true, false
		}
		eligible := in.format == extents && in.size > 0 && !in.realtime && in.count <= 21 && in.gen != 0 && in.birth != 0 && in.forkBlocks >= in.count
		return false, eligible && (in.mode == regular && in.links == 0 || in.mode == directory && in.links >= 2)
	}
	return parts == 3 && fields == 5 && size > 0 && size%16 == 0 && in.count == uint64(size/16), false
}

type releaseRange struct{ number, created, cancelled uint64 }

func (d *disk) releasedRange(n uint64) (releaseRange, bool) {
	var none releaseRange
	x := d.releases
	if x == nil || x.invalid || !x.complete || d.agblocks < 8 || d.agblocks%8 != 0 || d.inopb != 8 || d.block != 4096 || d.inodeSize != 512 {
		return none, false
	}
	off, e := d.inodeOffset(n)
	if e != nil {
		return none, false
	}
	start := off / d.block &^ 7
	agno, block := start/d.agblocks, start%d.agblocks
	if agno >= int64(len(d.groups)) || block > d.agSize(agno)-8 || d.overlapsLog(start, 8) {
		return none, false
	}
	sector := uint64(start) * 8
	created, end := x.created[sector], x.cancelled[sector]
	if created == 0 || created >= end || end >= d.logHead || x.cancelled[sector+32] != end {
		return none, false
	}
	a := &d.groups[agno]
	if !a.spaceOK || !a.filesOK {
		return none, false
	}
	// No inode chunk (including a partial chunk's holes) may still
	// intersect these former home blocks, even if all its slots are free.
	first := block * d.inopb
	i := sort.Search(len(a.inodes), func(i int) bool { return int64(a.inodes[i].first)+64 > first })
	if i < len(a.inodes) && int64(a.inodes[i].first) < first+64 {
		return none, false
	}
	if next, reserved := a.boundary(block, block+8); reserved || next != block+8 {
		return none, false
	}
	for k := block; k < block+8; k++ {
		if ok, e := a.unused(k); e != nil || !ok {
			return none, false
		}
	}
	return releaseRange{n, created, end}, true
}

func (s *scanner) prepareReleased(ctx context.Context) error {
	d := s.d
	if s.methods&released == 0 && s.methods != beforeTruncate {
		return nil
	}
	if s.methods == released {
		s.chunks = nil
	}
	x := d.releases
	if x != nil && x.data != nil && x.complete && !x.invalid {
		if e := x.data.finish(ctx, d, s.hist); e != nil {
			if !isolated(e) {
				return e
			}
			x.invalid = true
		}
	}
	if s.methods == beforeTruncate {
		if x == nil || x.invalid || !x.complete || x.data == nil || x.data.idx == nil {
			s.chunks = nil
			s.issues = append(s.issues, f.Finding{Check: "XFS before truncate", Result: "incomplete", Reason: "requires primary V5 4096/512, ordinary data section and a complete first-cycle internal allocation log ending in a clean unmount"})
		}
		return nil
	}
	if x == nil || x.invalid || !x.complete || x.data == nil && (s.rtUsage == nil || !d.rtSpace.spaceOK) {
		s.issues = append(s.issues, f.Finding{Check: "XFS released chunks", Result: "incomplete", Reason: "requires primary V5, 4096/512 layout, a complete clean first-cycle internal log with supported allocations and a checked realtime member or complete data-section allocation evidence"})
		return nil
	}
	for n, h := range s.hist {
		if e := ctx.Err(); e != nil {
			return e
		}
		if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) || len(h) < 2 || h[0].mode != 0 {
			continue
		}
		if entry, ok := d.releasedRange(n); ok {
			s.released = append(s.released, entry)
		}
	}
	slices.SortFunc(s.released, func(a, b releaseRange) int {
		if a.number < b.number {
			return -1
		}
		if a.number > b.number {
			return 1
		}
		return 0
	})
	return nil
}

// Unlike the ordinary recovery path, this one has NO current inode.
// The realtime profile requires the linked image at ICREATE. For the
// ordinary member, a later linked image requires a separate positive
// allocation proof in checkDataRelease. Both profiles require a unique
// cancellation pair and exclude all other incarnations.
func (d *disk) releasedVersion(ctx context.Context, r releaseRange, h []inode) (inode, bool, error) {
	var none inode
	if e := ctx.Err(); e != nil {
		return none, false, e
	}
	h, empty, chain := releaseFork(h, d.block)
	reservation := chain.first()
	if empty != 0 && empty < r.created || reservation != 0 && reservation < r.created {
		return none, false, nil
	}
	if r.created == 0 || r.created >= r.cancelled || len(h) < 2 || len(h) > 10 {
		return none, false, nil
	}
	retired, old := h[0], h[len(h)-1]
	if retired.number != r.number || retired.gen == 0 || retired.birth == 0 || retired.size != 0 || retired.count != 0 || retired.lsn > r.cancelled || !retired.releaseMapped || old.lsn < r.created || old.links == 0 || old.size <= 0 || old.count == 0 || !old.releaseMapped {
		return none, false, nil
	}
	plain := d.releases != nil && d.releases.data != nil
	if old.lsn != r.created && (!plain || old.gen == 0 || old.links != 1 || old.count > 21 || old.forkBlocks < old.count) {
		return none, false, nil
	}
	if plain == old.realtime || plain && d.rtBlocks != 0 {
		return none, false, nil
	}
	if _, ok := previous(retired, []inode{retired, old}); !ok {
		return none, false, nil
	}
	limit := retired.lsn
	cleared := false
	for i, v := range h[1 : len(h)-1] {
		if !v.releaseMapped || v.number != r.number || v.birth != old.birth || v.gen != old.gen || v.lsn <= old.lsn || v.lsn >= limit || v.links != 0 || v.mode != regular || v.format != extents || v.realtime != old.realtime {
			return none, false, nil
		}
		limit = v.lsn
		if v.size == 0 {
			if !old.realtime {
				// A staged truncation can remove whole trailing extents
				// before the free-space changes are committed. Every
				// retained record must be an exact, shrinking prefix.
				if v.count >= old.count || v.count != uint64(len(v.body)/16) || len(v.body)%16 != 0 || len(v.body) > len(old.body) || !bytes.Equal(v.body, old.body[:len(v.body)]) {
					return none, false, nil
				}
				if i > 0 && (h[i].size != 0 || h[i].count >= v.count) {
					return none, false, nil
				}
			}
			cleared = true
			continue
		}
		if v.size != old.size || v.count != old.count || !bytes.Equal(v.body, old.body) {
			return none, false, nil
		}
	}
	if !old.realtime {
		return old, true, nil
	}
	spans, e := d.fork(ctx, old)
	if e != nil || !d.completeRealtimeFork(old, spans) {
		return none, false, e
	}
	if cleared {
		before, proof, e := d.beforeRelease(ctx, retired, h)
		if e != nil || proof == nil || before.lsn != old.lsn {
			return none, false, e
		}
	}
	return old, true, nil
}

func (s *scanner) releasedObject(ctx context.Context, r releaseRange) (f.Object, bool, error) {
	var none f.Object
	d := s.d
	h := s.hist[r.number]
	old, ok, e := d.releasedVersion(ctx, r, h)
	if !ok || e != nil {
		return none, false, e
	}
	member, usage := d.rt, s.rtUsage
	support := f.Finding{Check: "XFS realtime", Result: "supplied", Reason: fmt.Sprintf("member %s, bitmap and summary agree, no other owner observed at creation or later, member identity and original bytes unconfirmed", d.rt.ID)}
	if !old.realtime {
		freed, err := s.checkDataRelease(ctx, r, old, h)
		if err != nil {
			if isolated(err) {
				return none, false, nil
			}
			return none, false, err
		}
		member, usage = d.m, s.usage
		support = f.Finding{Check: "XFS data allocation history", Result: "corroborated", Reason: fmt.Sprintf("release LSNs in logical order %016x, allocation changes corroborated, currently free, no metadata or other owner", freed)}
	}
	runs, e := d.mapping(ctx, old, true)
	if e != nil {
		return none, false, e
	}
	// Include contradictory claims inside the creation transaction.
	after := logged(old)
	after.Order--
	runs, discarded, e := usage.RestrictDeleted(ctx, member, after, owner(old), runs)
	if e != nil || discarded != 0 {
		return none, false, e
	}
	var end int64
	for _, run := range runs {
		if run.State != f.Data || run.Member != member.ID || run.Offset != end || run.Length <= 0 || run.Length > old.size-end {
			return none, false, nil
		}
		end += run.Length
	}
	if end != old.size {
		return none, false, nil
	}
	key := f.Key{Volume: d.id, Object: strconv.FormatUint(r.number, 10), Generation: strconv.FormatUint(uint64(old.gen), 10), Snapshot: fmt.Sprintf("released-%016x", r.created)}
	out := f.Object{Key: key, Status: f.Historical, Size: old.size, Runs: runs, RequirePartial: true, Evidence: []f.Finding{
		{Check: "XFS released chunks", Result: "corroborated", Reason: fmt.Sprintf("chunk creation %016x, linked fork %016x, generation %d, birth %016x, retirement %016x, two cancelled clusters %016x, entire former inode chunk absent and free", r.created, old.lsn, old.gen, old.birth, h[0].lsn, r.cancelled)},
		support,
		{Check: "historical ownership", Result: "unknown", Reason: "log-only historical extent hypothesis, no current inode or name proof, contents may have changed after deletion"},
	}}
	if !old.realtime {
		if times := d.releases.data.homeTiming(d, r); times.done != r.cancelled {
			out.Evidence = append(out.Evidence, f.Finding{Check: "XFS deferred chunk release", Result: "corroborated", Reason: fmt.Sprintf("paired cancellation and free intent %016x, matching completion and free-space change %016x for the entire former inode chunk", r.cancelled, times.done)})
			if times.follow != 0 {
				out.Evidence = append(out.Evidence, f.Finding{Check: "XFS shared completion", Result: "corroborated", Reason: fmt.Sprintf("completion %016x also logged a distinct non-overlapping intent matched by the next standalone completion and free-space change %016x", times.done, times.follow)})
			}
		}
	}
	if old.lsn > r.created {
		_, empty, chain := releaseFork(h, d.block)
		reservation := chain.first()
		if len(chain) > 1 {
			out.Evidence = append(out.Evidence, chain.evidence())
		}
		details := "first linked image"
		if empty != 0 {
			details = fmt.Sprintf("same-generation empty inode %016x", empty)
		}
		if reservation != 0 {
			details += fmt.Sprintf(", reserved unwritten extents %016x converted in place", reservation)
		}
		out.Evidence = append(out.Evidence, f.Finding{Check: "XFS staged allocation", Result: "corroborated", Reason: fmt.Sprintf("inode group %016x, %s, allocation verified for written fork %016x before retirement", r.created, details, old.lsn)})
	}
	return out, true, nil
}
