package xfs

import (
	"bytes"
	"context"
	"fmt"
	"hash/crc32"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Decode complete Linux little-endian transactions. A physical frame
// alone cannot establish a committed inode, directory or allocation change.
type logRecord struct {
	lsn       uint64
	previous  uint32
	count     uint32
	length    uint32
	sector    uint32
	unmount   bool
	inodes    []inode
	buffers   [][][]byte
	freeItems [][]byte
}

func logCRC(header, payload []byte) bool {
	// Historical kernels use one of two sizes due to structure alignment.
	for _, n := range []int{328, 324} {
		c := crc32.Update(0, table, header[:32])
		c = crc32.Update(c, table, []byte{0, 0, 0, 0})
		c = crc32.Update(c, table, header[36:n])
		if crc32.Update(c, table, payload) == le.Uint32(header[32:]) {
			return true
		}
	}
	return false
}
func (d *disk) logFrame(h, data []byte, sector uint32) (logFrame, error) {
	var r logFrame
	if len(h) != 512 || u32(h, 0) != 0xfeedbabe || u32(h, 4) == 0 || u32(h, 8) != 2 || u32(h, 300) != 1 || !bytes.Equal(h[304:320], d.uuid) || u32(h, 320) != 32768 {
		return r, f.ErrCorrupt
	}
	n := u32(h, 12)
	if n == 0 || n > 32768 || n%512 != 0 || int(n) != len(data) || u32(h, 20) != sector || u32(h, 16) != u32(h, 4) || !logCRC(h, data) {
		return r, f.ErrCorrupt
	}
	r.logRecord = logRecord{lsn: u64(h, 16), previous: u32(h, 36), count: u32(h, 40), sector: sector, length: n/512 + 1}
	if r.count == 0 || r.count > n/12 {
		return r, f.ErrCorrupt
	}
	b := bytes.Clone(data)
	for i := 0; i < int(n/512); i++ {
		if u32(b, i*512) != u32(h, 4) {
			return r, f.ErrCorrupt
		}
		copy(b[i*512:i*512+4], h[44+i*4:48+i*4])
	}
	if r.count == 1 && b[8] == 0xaa && b[9] == 0x20 {
		r.unmount = true
		return r, nil
	}
	r.tx = u32(b, 0)
	r.used = len(data)
	r.ops = make([]logOperation, 0, r.count)
	for i := uint32(0); i < r.count; i++ {
		if len(b) < 12 || u32(b, 0) != r.tx || b[8] != 0x69 {
			return r, f.ErrCorrupt
		}
		size := int64(u32(b, 4))
		if size > int64(len(b)-12) {
			return r, f.ErrCorrupt
		}
		flags := b[9]
		if flags == txStart && (i != 0 || size != 0) || flags == txCommit && (i+1 != r.count || size != 0) {
			return r, f.ErrCorrupt
		}
		r.ops = append(r.ops, logOperation{flags: flags, data: b[12 : 12+size]})
		b = b[12+size:]
	}
	r.trailing = len(b)
	return r, nil
}

func (d *disk) logItems(r logRecord, tx uint32, regions [][]byte) (logRecord, error) {
	if len(regions[0]) < 16 || string(regions[0][:4]) != "NART" || le.Uint32(regions[0][8:]) != tx {
		return r, f.ErrCorrupt
	}
	for i := 1; i < len(regions); {
		header := regions[i]
		if len(header) < 4 {
			return r, f.ErrCorrupt
		}
		parts := int(le.Uint16(header[2:]))
		if parts < 1 || parts > len(regions)-i {
			return r, f.ErrCorrupt
		}
		if d.releases != nil {
			if d.releases.data != nil && (le.Uint16(header) == extentFreeIntent || le.Uint16(header) == extentFreeDone) {
				r.freeItems = append(r.freeItems, header)
			}
			if e := d.releaseItem(header, parts, r.lsn); e != nil {
				return r, e
			}
		}
		if le.Uint16(header) == 0x123c {
			// Preserve the region grouping for optional allocation observations.
			// These buffers have already passed the containing log record CRC.
			r.buffers = append(r.buffers, regions[i:i+parts])
		}
		if le.Uint16(header) == 0x123b {
			coreLen, homeLen := 176, 176
			if d.v4 {
				coreLen, homeLen = 96, 100
			}
			if len(header) != 56 || parts < 2 || len(regions[i+1]) < coreLen || d.v4 && len(regions[i+1]) != coreLen {
				return r, f.ErrCorrupt
			}
			no := le.Uint64(header[16:])
			off, e := d.inodeOffset(no)
			loc, rel := le.Uint64(header[40:]), uint64(le.Uint32(header[52:]))
			if e != nil || loc > uint64(off/512) || loc*512+rel != uint64(off) {
				return r, f.ErrCorrupt
			}
			if d.v4 {
				span := uint64(le.Uint32(header[48:])) * 512
				if span == 0 || span > 1<<20 || rel+uint64(d.inodeSize) > span || loc*512+span > uint64(d.m.Size) || loc*512%uint64(d.block) != 0 || rel%uint64(d.inodeSize) != 0 || le.Uint32(header[4:])&1 == 0 {
					return r, f.ErrCorrupt
				}
			}
			core, e := d.decodeCore(regions[i+1], no, le)
			if e != nil {
				return r, e
			}
			core.lsn = r.lsn
			bodySize := int(le.Uint16(header[10:]))
			if bodySize > 0 {
				if parts < 3 || bodySize > len(regions[i+2]) || bodySize > int(d.inodeSize)-homeLen {
					return r, f.ErrCorrupt
				}
				if d.v4 {
					field := le.Uint32(header[4:])
					if d.v4Guard {
						expected := uint32(0)
						switch core.format {
						case local:
							expected = 2
						case extents:
							expected = 4
						case btree:
							expected = 8
						}
						if expected == 0 || field&14 != expected {
							return r, f.ErrCorrupt
						}
					}
					if core.format == local && field&2 == 0 || core.format == extents && field&4 == 0 {
						return r, f.ErrCorrupt
					}
					if b := int(core.v2core[82]) * 8; b != 0 && bodySize > b {
						return r, f.ErrCorrupt
					}
				}
				core.body = bytes.Clone(regions[i+2][:bodySize])
			}
			if d.releases != nil || d.plainRelease || d.wideRelease || d.aliasRelease {
				core.forkBlocks = le.Uint64(regions[i+1][64:])
				core.releaseMapped, core.coreOnly = releasedItem(header, parts, off, core)
				core.linkedCore = linkedCoreItem(header, parts, off, core)
			}
			r.inodes = append(r.inodes, core)
		}
		i += parts
	}
	return r, nil
}

func (d *disk) history(ctx context.Context) (map[uint64][]inode, error) {
	history, e := d.walkLog(ctx, nil)
	if e != nil && d.external {
		return nil, e
	}
	return history, e
}
func (d *disk) walkLog(ctx context.Context, visit func(logRecord) error) (map[uint64][]inode, error) {
	history := make(map[uint64][]inode)
	read, err := d.logReader()
	if err != nil {
		return history, err
	}
	size := d.logblocks * d.block
	if size > 512<<20 {
		return history, f.ErrBudget
	}
	// The first 512 bytes contain the header. A cycle number of zero is
	// uninitialized space. Retain positions first, reading only the linked chain.
	base := d.logstart * d.block
	entries := map[uint32]uint64{}
	var latest uint64
	for at := int64(0); at < size; at += 1 << 20 {
		chunk, e := read(ctx, base+at, min(1<<20, size-at))
		if e != nil {
			return history, e
		}
		for j := 0; j+512 <= len(chunk); j += 512 {
			b := chunk[j : j+512]
			if u32(b, 0) != 0xfeedbabe || u32(b, 4) == 0 {
				continue
			}
			if !bytes.Equal(b[304:320], d.uuid) {
				if d.secondary {
					return nil, fmt.Errorf("%w: XFS log identity mismatch on secondary layout", f.ErrCorrupt)
				}
				if d.external {
					return nil, fmt.Errorf("%w: external XFS log UUID mismatch", f.ErrCorrupt)
				}
				continue
			}
			sector := uint32((at + int64(j)) / 512)
			lsn := u64(b, 16)
			if uint32(lsn) != sector || uint32(lsn>>32) != u32(b, 4) {
				if d.secondary {
					return nil, fmt.Errorf("%w: XFS log position mismatch on secondary layout", f.ErrCorrupt)
				}
				if d.external {
					return nil, fmt.Errorf("%w: external XFS log sector or cycle mismatch", f.ErrCorrupt)
				}
				continue
			}
			if len(entries) >= 131072 {
				return nil, f.ErrBudget
			}
			entries[sector] = lsn
			latest = max(latest, lsn)
		}
	}
	if latest == 0 {
		if d.external {
			return nil, fmt.Errorf("%w: no XFS log header matching the data volume", f.ErrGap)
		}
		return history, nil
	}
	seen := f.NewWalkGuard(131072)
	current := uint32(latest)
	var count int
	var childLSN uint64
	var childSector uint32
	var tail uint64
	var anchored, tailSeen bool
	seenCount := 0
	var chain logAssembly
	for {
		lsn, exists := entries[current]
		if !exists {
			break
		}
		if e := seen.Visit(lsn); e != nil {
			return history, e
		}
		pos := int64(current) * 512
		h, e := read(ctx, base+pos, 512)
		if e != nil {
			return history, e
		}
		if current == 0 && u32(h, 32) == 0 && u32(h, 36) == 0xffffffff {
			if d.v4 {
				anchored, e = d.v4Anchor(ctx, childSector)
				if e != nil {
					return nil, e
				}
			} else {
				payload := d.releasePayload()
				anchored = u32(h, 4) == 1 && u32(h, 8) == 2 && int64(u32(h, 12)) == payload && u32(h, 40) == 1 && int64(childSector)*512 == payload+512
				if d.releases != nil && anchored {
					b, err := read(ctx, base+512, payload)
					if err != nil {
						return nil, err
					}
					if !d.releasedAnchor(h, b) {
						d.releases.invalid = true
					}
				}
			}
			break
		}
		n := int64(u32(h, 12))
		if n == 0 || n > 32768 || pos+512+n > size {
			return history, fmt.Errorf("%w: unsupported log geometry", f.ErrCorrupt)
		}
		b, e := read(ctx, base+pos+512, n)
		if e != nil {
			return history, e
		}
		frame, e := d.logFrame(h, b, current)
		record := frame.logRecord
		if e != nil {
			return history, fmt.Errorf("%w: unsupported or corrupt transaction at sector %d", e, current)
		}
		if d.releases != nil && d.wideRelease && (current%8 != 0 || (len(b)+512)%4096 != 0) {
			d.releases.invalid = true
		}
		if d.releases != nil && record.unmount && (childLSN != 0 || int64(len(b)) != d.releasePayload() || u32(b, 4) != 0 || u32(b, 8) != 0xaa200000 || le.Uint16(b[12:]) != 0x556e) {
			d.releases.invalid = true
		}
		if childLSN == 0 {
			if !record.unmount {
				// Only the external, fully linked first cycle is eligible.
				// Allocation history still requires a clean endpoint.
				if !d.external || visit != nil || record.lsn>>32 != 1 {
					return history, fmt.Errorf("%w: log has no clean terminal unmount", f.ErrCorrupt)
				}
				tail = u64(h, 24)
				if tail == 0 || tail > record.lsn || entries[uint32(tail)] != tail {
					return nil, fmt.Errorf("%w: unproven active log tail", f.ErrCorrupt)
				}
			}
		} else if record.lsn >= childLSN || uint64(record.sector+record.length)%uint64(size/512) != uint64(childSector) {
			return history, f.ErrCorrupt
		}
		seenCount++
		if record.lsn == tail {
			tailSeen = true
		}
		committed, ready, err := chain.accept(ctx, d, frame)
		if err != nil {
			return history, fmt.Errorf("%w: incomplete or corrupt XFS transaction at sector %d", err, current)
		}
		if ready {
			if d.releases != nil && d.releases.data != nil {
				if e := d.releases.data.capture(ctx, committed); e != nil {
					return history, e
				}
			}
			if visit == nil {
				if d.physMeta != nil {
					if err := d.rememberTargets(ctx, committed); err != nil {
						return history, err
					}
				}
				d.recordNodeWrites(committed)
				if err := d.rememberDirectories(ctx, committed); err != nil {
					return nil, err
				}
			}
			if visit != nil {
				if err := visit(committed); err != nil {
					return history, err
				}
			}
			for _, in := range committed.inodes {
				if count >= 1<<17 {
					return history, f.ErrBudget
				}
				history[in.number] = append(history[in.number], in)
				count++
			}
		}
		childSector = current
		childLSN = record.lsn
		if record.previous == 0xffffffff {
			break
		}
		if prev, ok := entries[record.previous]; !ok || prev >= record.lsn {
			if visit != nil || d.external {
				return history, fmt.Errorf("%w: missing log predecessor", f.ErrGap)
			}
			break
		}
		current = record.previous
	}
	if chain.unfinished() {
		return history, fmt.Errorf("%w: incomplete XFS log transaction", f.ErrGap)
	}
	if d.releases != nil {
		d.releases.complete = anchored && latest>>32 == 1 && tail == 0 && seenCount > 0 && len(entries) == seenCount+1
	}
	if d.v4 && (!anchored || latest>>32 != 1 || len(entries) != seenCount+1) {
		return nil, fmt.Errorf("%w: incomplete V4 transaction chain", f.ErrGap)
	}
	if d.secondary && seenCount == 0 {
		return nil, fmt.Errorf("%w: no verified terminal record for secondary geometry", f.ErrGap)
	}
	if d.external && seenCount == 0 {
		return nil, fmt.Errorf("%w: no verified external XFS log records", f.ErrGap)
	}
	if tail != 0 && (!anchored || !tailSeen || len(entries) != seenCount+1) {
		return nil, fmt.Errorf("%w: incomplete active XFS log chain", f.ErrGap)
	}
	if visit == nil {
		d.nodeLog.complete = anchored && latest>>32 == 1 && tail == 0 && seenCount > 0 && len(entries) == seenCount+1
	}
	d.logHead, d.activeTail = latest, tail
	d.cleanEndpoint = seenCount > 0 && tail == 0
	return history, nil
}

// A linked empty file and a sparse file with no data extents are both
// possible. But a fork-free checkpoint after an unlinked nonempty file
// of this same incarnation cannot establish either original. Look only
// through adjacent empty checkpoints. A prior linked file could have
// been deliberately truncated before unlinking.
func followsUnlinkedData(in inode, earlier []inode) bool {
	if in.count != 0 || len(in.body) != 0 {
		return false
	}
	limit := in.lsn
	for _, v := range earlier {
		if v.number != in.number || v.gen != in.gen || v.birth != in.birth ||
			v.mode != regular || v.format != extents || v.lsn == 0 || v.lsn >= limit {
			return false
		}
		if v.size != 0 || v.count != 0 || len(v.body) != 0 {
			return v.links == 0 && v.size > 0 && (v.count > 0 || in.links != 0 || in.size != v.size)
		}
		limit = v.lsn
	}
	return false
}

// Require a free inode proven by the allocation tree, its own checkpointed
// deletion, and the immediately preceding incarnation. Never pick a different
// generation simply because its file name or data still looks plausible.
func previous(now inode, list []inode) (inode, bool) {
	if now.mode != 0 || now.links != 0 || now.lsn == 0 || len(list) < 2 {
		return inode{}, false
	}
	retired := list[0]
	if retired.number != now.number || retired.mode != 0 || retired.links != 0 || retired.gen != now.gen || retired.birth != now.birth || retired.lsn != now.lsn {
		return inode{}, false
	}
	limit := retired.lsn
	var latest inode
	truncated := false
	for i, in := range list[1:] {
		if in.number != now.number || in.lsn == 0 || in.lsn >= limit || in.gen+1 != now.gen || in.birth != now.birth || in.mode != regular || in.format != extents {
			return inode{}, false
		}
		limit = in.lsn
		// Inactivation can commit a zero-size, zero-link checkpoint
		// separately from the actual retirement. It proves neither that
		// the linked file was empty nor that an older fork was sparse.
		if in.size == 0 && in.links == 0 && in.count == 0 && latest.lsn == 0 {
			truncated = true
			continue
		}
		if truncated && (in.links == 0 || in.size > 0 && in.count == 0) {
			return inode{}, false
		}
		if latest.lsn == 0 {
			latest = in
		}
		if in.realtime != latest.realtime || in.size != latest.size || in.count != latest.count || in.size == 0 && in.links == 0 {
			return inode{}, false
		}
		if in.size != 0 && in.count > 0 && len(in.body) == 0 {
			continue
		}
		if followsUnlinkedData(in, list[i+2:]) {
			return inode{}, false
		}
		return in, true
	}
	return inode{}, false
}
