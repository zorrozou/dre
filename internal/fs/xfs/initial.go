package xfs

import (
	"bytes"

	"context"
	"fmt"
	"math"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

var _ u.InitialVerifier = Driver{}

// Recognize only the two-sector initial unmount written by mkfs. Reading
// a run of zeros, an empty transaction list or a clean mount is insufficient.
// The fields not written by this formatter must still be zero.
func initialLog(uuid []byte) []byte {
	b := make([]byte, 1024)
	for off, n := range map[int]uint32{
		0: 0xfeedbabe, 4: 1, 8: 2, 12: 512, 16: 1, 24: 1, 36: math.MaxUint32, 40: 1,
		44: 0xb0c0d0d0, 300: 1, 320: 32768, 512: 1, 516: 8, 520: 0xaa200000, 524: 0x6e550000,
	} {
		be.PutUint32(b[off:], n)
	}
	copy(b[304:320], uuid)
	return b
}

// Empty initial logs can coexist with overwritten data. Demand two
// authenticated, independently ordered descriptions of each group's
// free extents, plus agreement with the primary free block counter.
func (d *disk) initialGroup(ctx context.Context, id int64) (int64, error) {
	h, e := d.header(ctx, id, true)
	if e != nil {
		return 0, e
	}
	a, c := int64(u32(h, 16)), int64(u32(h, 20))
	if a < 1 || a == c || c < 1 || a >= d.agSize(id) || c >= d.agSize(id) || u32(h, 28) != 1 || u32(h, 32) != 1 || u64(h, 208) != 0 {
		return 0, f.ErrCorrupt
	}
	if e = d.tree(ctx, id, true); e != nil {
		return 0, e
	}
	if d.reflink {
		d.groups[id].normalize()
		entries, pages, err := d.refcounts(ctx, id)
		if err != nil {
			return 0, err
		}
		if len(entries) != 0 || len(pages) != 1 {
			return 0, f.ErrCorrupt
		}
		if free, err := d.groups[id].unused(pages[0].first); err != nil || free {
			return 0, f.ErrCorrupt
		}
	}
	if d.rmap {
		d.groups[id].normalize()
		if err := d.protectReverse(ctx, id); err != nil {
			return 0, err
		}
		if d.groups[id].mapUnknown || d.groups[id].mapConflict || len(d.groups[id].mismatches) != 0 {
			return 0, f.ErrCorrupt
		}
	}
	rows := d.groups[id].extents
	origin := id * d.agblocks
	var longest int64
	for _, r := range rows {
		if r.first <= a && a < r.end || r.first <= c && c < r.end || r.first*d.block < 4*d.sector ||
			origin+r.first < d.logstart+d.logblocks && d.logstart < origin+r.end {
			return 0, f.ErrCorrupt
		}
		longest = max(longest, r.end-r.first)
	}
	if int64(u32(h, 56)) != longest {
		return 0, f.ErrCorrupt
	}
	for i, root := range []int64{a, c} {
		pos := (origin + root) * d.block
		b, e := d.read(ctx, pos, d.block)
		if e != nil {
			return 0, e
		}
		if string(b[:4]) != []string{"AB3B", "AB3C"}[i] || u16(b, 4) != 0 || int(u16(b, 6)) != len(rows) ||
			len(rows) > (len(b)-56)/8 || u64(b, 8) != math.MaxUint64 || u64(b, 16) != uint64(pos/512) ||
			u64(b, 24) != 0 || !bytes.Equal(b[32:48], d.meta) || int64(u32(b, 48)) != id || !checked(b, 52) {
			return 0, f.ErrCorrupt
		}
		if i == 1 {
			slices.SortFunc(rows, byLength)
		}
		for j, r := range rows {
			if int64(u32(b, 56+8*j)) != r.first || int64(u32(b, 60+8*j)) != r.end-r.first {
				return 0, f.ErrCorrupt
			}
		}
	}
	d.groups[id] = ag{}
	total := int64(u32(h, 52)) + int64(u32(h, 48))
	if total > d.agSize(id) || int64(u32(h, 48)) > (d.sector-36)/4 {
		return 0, f.ErrCorrupt
	}
	return total, nil
}

func (cfg Driver) InitialAllocation(ctx context.Context, v f.Volume) (u.Provider, string, error) {
	m, e := v.Single()
	if e != nil {
		return nil, "", e
	}
	g, p, e := detect(ctx, m)
	if e != nil || !p.Matched || p.Unsupported != "" || g.external || g.rtBlocks != 0 || g.logblocks*g.block < 1024 || g.logblocks*g.block > 512<<20 || g.ags > 4096 {
		return nil, "", e
	}
	d := &disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	sb, e := d.read(ctx, 0, d.sector)
	if e != nil {
		return nil, "", e
	}
	if u64(sb, 128) < 3 || u64(sb, 136) != u64(sb, 128)-3 || u64(sb, 240) != 0 {
		return nil, "", nil
	}
	start, size := g.logstart*g.block, g.logblocks*g.block
	b, e := d.read(ctx, start, 1024)
	if e != nil || !bytes.Equal(b, initialLog(g.uuid)) {
		return nil, "", e
	}
	zero := make([]byte, 1<<20)
	for off := int64(1024); off < size; {
		n := min(int64(len(zero)), size-off)
		data, e := d.read(ctx, start+off, n)
		if e != nil {
			return nil, "", e
		}
		if !bytes.Equal(data, zero[:n]) {
			return nil, "", f.ErrCorrupt
		}
		off += n
	}
	var free int64
	for id := int64(0); id < g.ags; id++ {
		n, e := d.initialGroup(ctx, id)
		if e != nil {
			return nil, "", e
		}
		free += n
	}
	if uint64(free) != u64(sb, 144) {
		return nil, "", f.ErrCorrupt
	}
	return cfg, fmt.Sprintf("XFS initial unmount at %d, %d log bytes checked, %d groups with both free-space trees and %d free blocks", start, size, g.ags, free), nil
}
