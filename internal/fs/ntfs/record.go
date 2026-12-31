// Package ntfs decodes NTFS volumes from authorized, immutable byte views.
package ntfs

import (
	"context"
	"encoding/binary"
	"fmt"
	dn "github.com/zorrozou/dre/pkg/names"
	"math"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct{ directoryPages, rootPages bool }

func (Driver) Spec() f.Spec { return f.Spec{Name: "ntfs", Version: "17"} }

var le = binary.LittleEndian

func u16(b []byte, i int) uint16 { return le.Uint16(b[i:]) }
func u32(b []byte, i int) uint32 { return le.Uint32(b[i:]) }
func u64(b []byte, i int) uint64 { return le.Uint64(b[i:]) }

type geometry struct {
	sector, cluster, recordSize, indexSize, limit, mft, mirror int64
	id                                                         string
}

func boot(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	b, ok, e := f.Exact(ctx, m.View, 0, 512)
	if e != nil || !ok {
		return geometry{}, f.Probe{Reason: "no complete NTFS boot record"}, e
	}
	return decodeBoot(b, m.Size)
}
func decodeBoot(b []byte, length int64) (geometry, f.Probe, error) {
	var g geometry
	p := f.Probe{Reason: "no complete NTFS boot record"}
	if len(b) < 512 || string(b[3:11]) != "NTFS    " {
		return g, p, nil
	}
	p.Matched = true
	p.Reason = "NTFS OEM identifier"
	g.id = fmt.Sprintf("%016x", u64(b, 72))
	p.VolumeID = g.id
	bad := func(reason string) (geometry, f.Probe, error) {
		p.Unsupported = reason
		return g, p, nil
	}
	if u16(b, 510) != 0xaa55 {
		return bad("invalid boot signature")
	}
	g.sector = int64(u16(b, 11))
	if g.sector < 512 || g.sector > 4096 || g.sector&(g.sector-1) != 0 {
		return bad("invalid sector unit")
	}
	spc := int64(b[13])
	if spc >= 0xf4 {
		spc = 1 << uint(256-spc)
	}
	if spc <= 0 || spc&(spc-1) != 0 || spc > 2<<20/g.sector {
		return bad("invalid cluster unit")
	}
	g.cluster = g.sector * spc
	g.indexSize = indexUnit(b[68], g.cluster)
	n := u64(b, 40)
	if n == 0 || n > uint64(length/g.sector) {
		return bad("declared sector count outside volume")
	}
	g.limit = int64(n) * g.sector
	size := int64(int8(b[64]))
	if size < 0 {
		if size < -16 {
			return bad("oversized record")
		}
		g.recordSize = 1 << uint(-size)
	} else {
		g.recordSize = g.cluster * size
	}
	if g.recordSize < 512 || g.recordSize > 65536 || g.recordSize&(g.recordSize-1) != 0 || g.recordSize > g.limit {
		return bad("invalid record geometry")
	}
	for _, field := range []int{48, 56} {
		if u64(b, field) == 0 || u64(b, field) > uint64((g.limit-g.recordSize)/g.cluster) {
			return bad("MFT or mirror outside volume")
		}
	}
	g.mft = int64(u64(b, 48)) * g.cluster
	g.mirror = int64(u64(b, 56)) * g.cluster
	if g.mft == g.mirror {
		return bad("MFT and mirror coincide")
	}
	p.BlockSize = g.cluster
	p.Reason = "NTFS boot geometry in range"
	return g, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	_, p, e := boot(ctx, m)
	return p, e
}

const (
	attrList   = 0x20
	filename   = 0x30
	dataAttr   = 0x80
	bitmapAttr = 0xb0
)

type attribute struct {
	kind              uint32
	name              string
	flags, instance   uint16
	carrier           *record
	joined            []f.Run
	proof             string
	nonresident       bool
	pos, valuePos     int
	bytes             []byte
	size, initialized int64
}
type record struct {
	number            uint64
	seq, flags        uint16
	used, usa, stride int
	bytes             []byte
	base              uint64
	attrs             []attribute
}

func (r record) live() bool      { return r.flags&1 != 0 }
func (r record) directory() bool { return r.flags&2 != 0 }
func (r record) unlisted() bool {
	for _, a := range r.attrs {
		if a.kind == attrList {
			return false
		}
	}
	return true
}
func (r record) find(kind uint32) (attribute, bool) {
	for _, a := range r.attrs {
		if a.kind == kind && a.name == "" {
			return a, true
		}
	}
	return attribute{}, false
}

// fixup verifies every protected tail before exposing any restored byte.
// Keep the array offset so resident payloads can map those bytes back to the
// original image instead of exporting the on-disk sequence marker.
func fixup(raw []byte, magic string, sector int64) ([]byte, int, int, error) {
	if len(raw) < 42 || string(raw[:4]) != magic {
		return nil, 0, 0, f.ErrCorrupt
	}
	usa, n := int(u16(raw, 4)), int(u16(raw, 6))
	if n < 2 || len(raw)%(n-1) != 0 {
		return nil, 0, 0, f.ErrCorrupt
	}
	stride := len(raw) / (n - 1)
	if stride != 512 && int64(stride) != sector || stride < 512 || stride > 4096 || usa < 8 || usa%2 != 0 || usa+n*2 > stride-2 {
		return nil, 0, 0, f.ErrCorrupt
	}
	for i := 1; i < n; i++ {
		if u16(raw, i*stride-2) != u16(raw, usa) {
			return nil, 0, 0, f.ErrCorrupt
		}
	}
	b := append([]byte(nil), raw...)
	for i := 1; i < n; i++ {
		copy(b[i*stride-2:i*stride], raw[usa+2*i:usa+2*i+2])
	}
	return b, usa, stride, nil
}
func text(b []byte) (string, bool) {
	if len(b) > 510 {
		return "", false
	}
	name, ok := dn.Decode(string(b), dn.UTF16LE)
	return name, ok && !strings.ContainsAny(name, "\x00/\\:")
}
func parseAttribute(b []byte, pos int) (attribute, error) {
	var a attribute
	if len(b) < 24 || len(b)%8 != 0 || b[8] > 1 {
		return a, f.ErrCorrupt
	}
	a = attribute{kind: u32(b, 0), instance: u16(b, 14), nonresident: b[8] == 1, flags: u16(b, 12), pos: pos, bytes: b}
	minHeader := 24
	if a.nonresident {
		minHeader = 64
	}
	if len(b) < minHeader {
		return a, f.ErrCorrupt
	}
	nameEnd := minHeader
	if b[9] != 0 {
		i, n := int(u16(b, 10)), int(b[9])*2
		if i < minHeader || i+n > len(b) {
			return a, f.ErrCorrupt
		}
		name, ok := text(b[i : i+n])
		if !ok {
			return a, f.ErrCorrupt
		}
		a.name = name
		nameEnd = i + n
	}
	if !a.nonresident {
		off := int(u16(b, 20))
		n := int64(u32(b, 16))
		if off < nameEnd || int64(len(b)-off) < n {
			return a, f.ErrCorrupt
		}
		a.size = n
		a.initialized = n
		a.valuePos = pos + off
		a.bytes = b[off : off+int(n)]
	} else {
		if int(u16(b, 32)) < nameEnd {
			return a, f.ErrCorrupt
		}
		// Only the first segment owns the size fields.
		if u64(b, 16) != 0 {
			return a, nil
		}
		if u64(b, 48) > math.MaxInt64 || u64(b, 56) > u64(b, 48) {
			return a, f.ErrCorrupt
		}
		a.size = int64(u64(b, 48))
		a.initialized = int64(u64(b, 56))
	}
	return a, nil
}
func parse(raw []byte, number uint64, g geometry) (record, error) {
	var r record
	if int64(len(raw)) != g.recordSize {
		return r, f.ErrRange
	}
	b, usa, stride, e := fixup(raw, "FILE", g.sector)
	if e != nil {
		return r, e
	}
	used := int64(u32(b, 24))
	start := int(u16(b, 20))
	if usa < 42 || usa+int(u16(b, 6))*2 > start || start%8 != 0 || int64(start)+4 > used || used > int64(len(b)) || int64(u32(b, 28)) != g.recordSize {
		return r, f.ErrCorrupt
	}
	if usa >= 48 && u32(b, 44) != 0 && uint64(u32(b, 44)) != number {
		return r, f.ErrCorrupt
	}
	r = record{number: number, seq: u16(b, 16), flags: u16(b, 22), used: int(used), usa: usa, stride: stride, bytes: b, base: u64(b, 32)}
	for i := start; i+4 <= r.used; {
		kind := u32(b, i)
		if kind == math.MaxUint32 {
			return r, nil
		}
		if i+16 > r.used || kind == 0 || len(r.attrs) > 1024 {
			return r, f.ErrCorrupt
		}
		n := int64(u32(b, i+4))
		if n < 24 || n > int64(r.used-i) {
			return r, f.ErrCorrupt
		}
		a, e := parseAttribute(b[i:i+int(n)], i)
		if e != nil {
			return r, e
		}
		r.attrs = append(r.attrs, a)
		i += int(n)
	}
	return r, f.ErrCorrupt
}
