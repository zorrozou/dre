package xfs

import (
	"bytes"
	"cmp"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// V4 does not carry V5 metadata checksums or owner stamps. Never relax
// the ordinary driver's checks. The separate method accepts only dir2,
// 32-bit link counts, flagged extents, an internal v2 log, and the
// unambiguous feature-word representation. No sharing or folded names.
func v4Superblock(b []byte) bool {
	version, features := u16(b, 100), u32(b, 200)
	const required = 0x20 | 0x400 | 0x1000 | 0x2000
	if version&required != required || version&(0x200|0x4000) != 0 || u16(b, 176) != 0 || features & ^uint32(0x28a) != 0 || u32(b, 204) != features || version&0x8000 == 0 && features != 0 {
		return false
	}
	sector := u16(b, 102)
	if version&0x800 != 0 {
		if b[193] != b[121] || u16(b, 194) != sector || u32(b, 196) != uint32(sector) {
			return false
		}
	} else if sector != 512 || b[193] != 0 || u16(b, 194) != 0 || u32(b, 196) > 1 {
		return false
	}
	return len(bytes.Trim(b[208:], "\x00")) == 0
}

// These fields precede the extended V5 sections. A secondary copy cannot
// authenticate an AG on its own, even when both AG numbers are correct.
func v4AGHeader(b []byte, space bool) bool {
	depth := func(at int) bool { return u32(b, at) > 0 && u32(b, at) <= v4MaxLevels }
	if space {
		return u32(b, 24) == 0 && depth(28) && depth(32) && u32(b, 36) == 0 && u32(b, 16) != u32(b, 20) && len(bytes.Trim(b[64:], "\x00")) == 0
	}
	return depth(24) && len(bytes.Trim(b[296:], "\x00")) == 0
}

func byLength(a, b region) int {
	if c := cmp.Compare(a.end-a.first, b.end-b.first); c != 0 {
		return c
	}
	return cmp.Compare(a.first, b.first)
}

// Each V4 metadata reservation must be distinct, completely allocated,
// and outside the free space indexes. V4 cannot authenticate a tree block
// using its own address, UUID, or CRC.
func (d *disk) checkV4Reservations(id int64, a *ag) error {
	if !a.filesOK || !a.spaceOK {
		return f.ErrCorrupt
	}
	if d.logstart/d.agblocks == id {
		p := d.logstart - id*d.agblocks
		a.system = append(a.system, region{p, p + d.logblocks})
	}
	slices.SortFunc(a.system, func(i, j region) int { return cmp.Compare(i.first, j.first) })
	var end int64
	i := 0
	for _, r := range a.system {
		for i < len(a.extents) && a.extents[i].end <= r.first {
			i++
		}
		if r.first < end || r.end <= r.first || r.end > d.agSize(id) || i < len(a.extents) && a.extents[i].first < r.end {
			return f.ErrCorrupt
		}
		end = r.end
	}
	return nil
}

func (d *disk) v4Anchor(ctx context.Context, next uint32) (bool, error) {
	n := max(int64(1024), d.sector)
	if int64(next)*512 != n || d.logblocks*d.block < n {
		return false, nil
	}
	actual, e := d.read(ctx, d.logstart*d.block, n)
	if e != nil {
		return false, e
	}
	want := make([]byte, n)
	copy(want, initialLog(d.uuid))
	be.PutUint32(want[12:], uint32(n-512))
	for at := 1024; at < len(want); at += 512 {
		be.PutUint32(want[at:], 1)
	}
	return bytes.Equal(actual, want), nil
}
