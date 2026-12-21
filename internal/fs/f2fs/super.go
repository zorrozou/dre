// Package f2fs reads regular files from a verified, clean checkpoint on a
// single 4 KiB-block image. It never repairs or rolls forward a checkpoint.
package f2fs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	magic       = 0xf2f52010
	blockSize   = 4096
	perSeg      = 512
	maxSegments = 1 << 19
	maxNodes    = 1 << 17
	inodeCRC    = 0x20
	sbCRC       = 0x800
	extraAttr   = 8
	flexAttr    = 64
)

var le = binary.LittleEndian

func u16(b []byte, i int) uint16       { return le.Uint16(b[i:]) }
func u32(b []byte, i int) uint32       { return le.Uint32(b[i:]) }
func u64(b []byte, i int) uint64       { return le.Uint64(b[i:]) }
func crc(seed uint32, b []byte) uint32 { return ^crc32.Update(^seed, crc32.IEEETable, b) }

var unsupported = errors.New("unsupported F2FS features or checkpoint")

func damage(e error) bool { return errors.Is(e, f.ErrGap) || errors.Is(e, f.ErrCorrupt) }

type geometry struct {
	uuid                                        [16]byte
	blocks                                      uint64
	cp, sit, nat, ssa, main, segments, features uint32
}

func parseSuper(b []byte, size int64) (geometry, error) {
	var g geometry
	if len(b) != 3072 || u32(b, 0) != magic {
		return g, f.ErrCorrupt
	}
	features := u32(b, 2180)
	if features&sbCRC != 0 && (u32(b, 32) != 3068 || u32(b, 3068) != crc(magic, b[:3068])) {
		return g, f.ErrCorrupt
	}
	g = geometry{uuid: [16]byte(b[108:124]), blocks: u64(b, 36), cp: u32(b, 76), sit: u32(b, 80), nat: u32(b, 84), ssa: u32(b, 88), main: u32(b, 92), segments: u32(b, 68), features: features}
	if g.uuid == ([16]byte{}) || u16(b, 4) != 1 || u32(b, 8) < 9 || u32(b, 8) > 12 || u32(b, 12) != 12-u32(b, 8) || u32(b, 16) != 12 || u32(b, 20) != 9 || g.blocks > uint64(size/blockSize) || g.blocks > math.MaxUint32 {
		return g, f.ErrCorrupt
	}
	if g.cp < 2 || g.cp != u32(b, 72) || u32(b, 52) != 2 || g.segments == 0 || u32(b, 96) != 3 || u32(b, 100) != 1 || u32(b, 104) != 2 {
		return g, f.ErrCorrupt
	}
	pos := uint64(g.cp)
	for i, at := range []uint32{g.sit, g.nat, g.ssa, g.main} {
		segments := u32(b, 52+4*i)
		if segments == 0 || (i == 1 || i == 2) && segments%2 != 0 {
			return g, f.ErrCorrupt
		}
		pos += uint64(segments) * perSeg
		if pos != uint64(at) {
			return g, f.ErrCorrupt
		}
	}
	end := uint64(g.main) + uint64(g.segments)*perSeg
	if end > g.blocks || end != uint64(g.cp)+uint64(u32(b, 48))*perSeg || g.main-g.ssa < g.segments {
		return g, f.ErrCorrupt
	}
	const supported = uint32(extraAttr | inodeCRC | flexAttr | sbCRC | 0x100 | 0x200)
	if features&^supported != 0 || g.segments > maxSegments || features&(inodeCRC|flexAttr) != 0 && features&extraAttr == 0 || u32(b, 1664) != 0 || b[2201] != 0 {
		return g, unsupported
	}
	return g, nil
}

type Driver struct{}

func (Driver) Spec() f.Spec         { return f.Spec{Name: "f2fs", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true} }

type disk struct {
	geometry
	member f.Member
	id     string
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no valid single-device F2FS superblock"}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	if m.Size < 2*blockSize {
		return nil, p, nil
	}
	var d *disk
	for _, pos := range []int64{1024, blockSize + 1024} {
		b, ok, e := f.Exact(ctx, m.View, pos, 3072)
		if e != nil {
			return nil, p, e
		}
		if !ok {
			continue
		}
		g, e := parseSuper(b, m.Size)
		if e != nil && !errors.Is(e, unsupported) {
			continue
		}
		if d == nil {
			p = f.Probe{Matched: true, VolumeID: fmt.Sprintf("%x", g.uuid), BlockSize: blockSize, Reason: fmt.Sprintf("F2FS geometry from byte %d, %d main segments", pos, g.segments)}
		}
		if e != nil {
			p.Unsupported = e.Error()
			return nil, p, nil
		}
		if d != nil && d.geometry != g {
			p.Unsupported = "inconsistent F2FS superblocks"
			return nil, p, nil
		}
		if d == nil {
			d = &disk{geometry: g, member: m, id: p.VolumeID}
		}
	}
	return d, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, current, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || p != current || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	return d.scan(ctx)
}
func (d *disk) read(ctx context.Context, block uint32) ([]byte, error) {
	if uint64(block) >= d.blocks {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.member.View, int64(block)*blockSize, blockSize)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
