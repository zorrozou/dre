package ext4

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

var _ u.InitialVerifier = Driver{}

// A dedicated map for an initialized replacement only. A block may be
// inside a cluster, or have no on-disk bitmap yet. Never feed these bits
// to the ordinary block-at-a-time inode or recovery paths.
type initialAllocation struct {
	Driver
	probe                   f.Probe
	volume, version, member string
	unit                    int64
	first                   int64
	groups                  []initialGroup
}
type initialGroup struct {
	first, count int64
	bits         []byte
	synthesized  bool
}

func (a *initialAllocation) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	if ctx.Err() != nil {
		return f.Probe{}, ctx.Err()
	}
	if v.ID() != a.volume || v.Version() != a.version {
		return f.Probe{}, f.ErrCorrupt
	}
	return a.probe, nil
}
func (*initialAllocation) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	return nil, f.ErrRange
}
func (a *initialAllocation) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	expected, e := a.Probe(ctx, v)
	if e != nil {
		return e
	}
	if p != expected || q.Member != a.member {
		return f.ErrRange
	}
	if a.first != 0 {
		if s, ok := q.Clip(f.Span{Length: a.first}); ok {
			if e := emit(u.Observation{Span: s, Kind: u.Reserved, Source: "ext4 boot area", Confirmed: true}); e != nil {
				return e
			}
		}
	}
	for i, g := range a.groups {
		if e := ctx.Err(); e != nil {
			return e
		}
		area := f.Span{Offset: g.first, Length: g.count * a.unit}
		if _, ok := q.Clip(area); !ok {
			continue
		}
		why := fmt.Sprintf("ext4 initial group %d, %d-byte units, reconstructed metadata reservations %t", i, a.unit, g.synthesized)
		if e := q.Units(ctx, area, a.unit, why, func(j int64) (u.Kind, error) {
			if g.bits[j/8]&(1<<uint(j%8)) != 0 {
				return u.Used, nil
			}
			return u.Free, nil
		}, emit); e != nil {
			return e
		}
	}
	return nil
}

// Only an exact, empty initial JBD2 header followed by a fully readable
// zero ring is eligible. Check inode 8 through the new allocation map.
func (d *disk) initialJournal(ctx context.Context, v f.Volume, sb []byte) (string, error) {
	if d.journalInode == 0 {
		if u32(sb, 92)&4 != 0 || u32(sb, 224) != 0 || u32(sb, 228) != 0 || !bytes.Equal(sb[208:224], make([]byte, 16)) {
			return "", f.ErrCorrupt
		}
		return "no journal declared", nil
	}
	if d.journalInode != 8 || d.journalUUID != ([16]byte{}) || u32(sb, 228) != 0 || u32(sb, 100)&0x200 != 0 {
		return "", f.ErrCorrupt
	}
	in, e := d.inodeAt(ctx, 8)
	if e != nil {
		return "", e
	}
	if in.size < 1024*d.block || in.size%d.block != 0 || in.size > 512<<20 || in.flags&(inlineFlag|extentFlag) != extentFlag {
		return "", f.ErrCorrupt
	}
	h := &history{}
	scan := scanner{d: d, vol: v}
	if e := scan.openInternal(ctx, h); e != nil {
		if errors.Is(e, jbd2.ErrUnsupported) {
			return "", f.ErrCorrupt
		}
		return "", e
	}
	if len(h.index.Transactions) != 0 || h.index.Rejected != 0 || h.index.Barrier != "" {
		return "", f.ErrCorrupt
	}
	head := make([]byte, 1024)
	for pos, n := range map[int]uint32{0: 0xc03b3998, 4: 4, 12: uint32(d.block), 16: uint32(in.size / d.block), 20: 1, 24: 1, 64: 1} {
		binary.BigEndian.PutUint32(head[pos:], n)
	}
	copy(head[48:64], sb[104:120])
	data, ok, e := f.Exact(ctx, h.view, 0, 1024)
	if e != nil {
		return "", e
	}
	if !ok || !bytes.Equal(data, head) {
		return "", f.ErrCorrupt
	}
	zero := make([]byte, 1<<20)
	for at := int64(1024); at < in.size; {
		n := min(int64(len(zero)), in.size-at)
		b, ok, e := f.Exact(ctx, h.view, at, n)
		if e != nil {
			return "", e
		}
		if !ok || !bytes.Equal(b, zero[:n]) {
			return "", f.ErrCorrupt
		}
		at += n
	}
	return fmt.Sprintf("empty initialized journal, %d bytes in %d extents", in.size, len(h.mapping)), nil
}

func (cfg Driver) InitialAllocation(ctx context.Context, v f.Volume) (u.Provider, string, error) {
	m, e := v.Single()
	if e != nil {
		return nil, "", e
	}
	sb, ok, e := f.Exact(ctx, m.View, 1024, 1024)
	if e != nil || !ok {
		return nil, "", e
	}
	g, p, e := decodeExt(sb, m.Size, true)
	if e != nil || !p.Matched || p.Unsupported != "" || !g.metadata || g.orphanPresent || g.lastOrphan != 0 ||
		u16(sb, 58) != 1 || u16(sb, 90) != 0 || u32(sb, 44) != 0 || u16(sb, 52) != 0 || g.firstInode != 11 || g.groups*g.ipg != g.inodes {
		return nil, "", e
	}
	active := int64(11)
	if g.orphanFile != 0 {
		if g.orphanFile != 12 {
			return nil, "", f.ErrCorrupt
		}
		active++
	}
	if g.ipg < active || g.inodes-int64(u32(sb, 16)) != active {
		return nil, "", f.ErrCorrupt
	}
	// Validate independent block and cluster geometry before allocating.
	clusters := int64(u32(sb, 36))
	if clusters < 8 || clusters%8 != 0 || clusters > 8*g.block || g.bpg%clusters != 0 ||
		u32(sb, 100)&0x200 == 0 && (g.bpg != clusters || u32(sb, 28) != u32(sb, 24)) {
		return nil, "", f.ErrCorrupt
	}
	ratio := g.bpg / clusters
	if ratio < 1 || ratio&(ratio-1) != 0 || (g.blocks-g.first)%ratio != 0 ||
		g.groups*(clusters+g.ipg) > 1<<29 {
		return nil, "", f.ErrCorrupt
	}
	g.tablesBackup = &tableGeometry{slots: map[int64]bool{0: true}, reserved: int64(u16(sb, 206))}
	d := &disk{geometry: g, member: m, cache: map[int64][]byte{}, reservedBlocks: map[int64]bool{}}
	raw, e := d.read(ctx, (g.first+1)*g.block, g.descSize*g.groups)
	if e != nil {
		return nil, "", e
	}
	model := &initialAllocation{Driver: cfg, probe: p, volume: v.ID(), version: v.Version(), member: m.ID, unit: g.block * ratio, first: g.block * g.first, groups: make([]initialGroup, g.groups)}
	groups := make([]group, g.groups)
	for gi := int64(0); gi < g.groups; gi++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		item, valid := g.descriptor(gi, raw[gi*g.descSize:(gi+1)*g.descSize])
		if !valid || item.invalid || item.flags&^uint16(7) != 0 || gi == 0 && item.flags&3 != 0 {
			return nil, "", f.ErrCorrupt
		}
		groups[gi] = item
		if backupGroup(gi, g, sb) {
			g.tablesBackup.slots[gi] = true
		}
		first := g.first + gi*g.bpg
		model.groups[gi] = initialGroup{first: first * g.block, count: min(g.bpg, g.blocks-first) / ratio, bits: make([]byte, clusters/8), synthesized: item.flags&2 != 0}
	}
	if !d.tableRanges(groups) {
		return nil, "", f.ErrCorrupt
	}
	d.installGroups(groups)
	// Metadata can reside in another group (flex_bg). Mark its physical
	// clusters before examining any uninitialized group.
	mark := func(block, n int64) {
		start, end := (block-g.first)/ratio, (block+n-1-g.first)/ratio
		for j := start; j <= end; j++ {
			at := j % clusters
			model.groups[j/clusters].bits[at/8] |= 1 << uint(at%8)
		}
	}
	for gi := range g.tablesBackup.slots {
		mark(g.first+gi*g.bpg, g.tablesBackup.span(g))
	}
	for _, item := range groups {
		mark(item.inodeMap, 1)
		mark(item.blockMap, 1)
		mark(item.table, (g.ipg*g.inodeSize+g.block-1)/g.block)
	}
	var free int64
	lazy := 0
	for gi, item := range groups {
		if e := ctx.Err(); e != nil {
			return nil, "", e
		}
		desc := raw[int64(gi)*g.descSize : int64(gi+1)*g.descSize]
		count := func(at int) int64 {
			n := int64(u16(desc, at))
			if g.descSize == 64 {
				n |= int64(u16(desc, at+32)) << 16
			}
			return n
		}
		want := int64(0)
		if gi == 0 {
			want = active
		}
		if count(14) != g.ipg-want {
			return nil, "", f.ErrCorrupt
		}
		if item.flags&1 == 0 {
			if _, e := d.allocation(ctx, int64(gi), 0, true); e != nil {
				return nil, "", e
			}
			actual := d.cache[int64(gi)*2+1]
			for j, v := range actual {
				n := max(0, min(8, want-int64(j)*8))
				if v != byte((1<<n)-1) {
					return nil, "", f.ErrCorrupt
				}
			}
		}
		row := &model.groups[gi]
		bitmap := row.bits
		if row.synthesized {
			if gi == 0 || item.flags&1 == 0 || item.blockCRC != 0 {
				return nil, "", f.ErrCorrupt
			}
			lazy++
		} else {
			data, e := d.read(ctx, item.blockMap*g.block, clusters/8)
			if e != nil {
				return nil, "", e
			}
			got := rawCRC(g.seed, data)
			if g.descSize == 32 {
				got &= 0xffff
			}
			if got != item.blockCRC {
				return nil, "", f.ErrCorrupt
			}
			for j, b := range bitmap {
				if b&^data[j] != 0 {
					return nil, "", f.ErrCorrupt
				}
			}
			bitmap = data
			row.bits = data
		}
		used := int64(0)
		for j, b := range bitmap {
			n := max(0, min(8, row.count-int64(j)*8))
			mask := byte((1 << n) - 1)
			if !row.synthesized && b|mask != 0xff {
				return nil, "", f.ErrCorrupt
			}
			used += int64(bits.OnesCount8(b & mask))
		}
		if row.count-used != count(12) {
			return nil, "", f.ErrCorrupt
		}
		free += row.count - used
	}
	if uint64(free*ratio) != uint64(u32(sb, 12))|uint64(u32(sb, 344))<<32 {
		return nil, "", f.ErrCorrupt
	}
	why, e := d.initialJournal(ctx, v, sb)
	if e != nil {
		return nil, "", e
	}
	return model, fmt.Sprintf("ext4 initial metadata and allocation, %s, %d groups, %d uninitialized, %d-byte units, %d free units", why, g.groups, lazy, model.unit, free), nil
}
