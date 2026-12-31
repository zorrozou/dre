// Package xfs implements read-only XFS discovery through the filesystem
// extension API. Encoded filesystem blocks and absolute disk blocks differ.
package xfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math"
	"math/bits"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

type Driver struct {
	methods     methodSet
	backup      bool
	surviving   bool
	knownStride int64
	truncated   bool
	v4          bool
	v4Primary   bool
	v4Secondary bool
	v4Prefix    *v4Capture
	v4Owners    bool
}

func (Driver) Spec() f.Spec { return f.Spec{Name: "xfs", Version: "63"} }

var be = binary.BigEndian
var le = binary.LittleEndian
var table = crc32.MakeTable(crc32.Castagnoli)

func u16(b []byte, i int) uint16 { return be.Uint16(b[i:]) }
func u32(b []byte, i int) uint32 { return be.Uint32(b[i:]) }
func u64(b []byte, i int) uint64 { return be.Uint64(b[i:]) }
func checked(b []byte, pos int) bool {
	if pos < 0 || pos > len(b)-4 {
		return false
	}
	h := crc32.Update(0, table, b[:pos])
	h = crc32.Update(h, table, []byte{0, 0, 0, 0})
	return crc32.Update(h, table, b[pos+4:]) == le.Uint32(b[pos:])
}
func pow2(n int64) bool { return n > 0 && n&(n-1) == 0 }

type geometry struct {
	v4OwnerSB    []byte
	parents      bool
	needsRepair  bool
	exchange     bool
	plainRelease bool
	wideRelease  bool
	aliasRelease bool
	reflink      bool
	rmap         bool
	inoalign     int64
	v4Lazy       bool
	v4           bool   // V4 is opt-in. Never fall back on a failed V5 CRC.
	remaining    []bool // only the allocation groups verified after root loss
	rtGeometry
	block, sector, blocks, agblocks, ags, inodeSize, inopb, dirBlock int64
	agbits, inobits                                                  uint
	logstart, logblocks                                              int64
	ftype, sparse, external                                          bool
	root, rbm, rsum                                                  uint64
	quotas                                                           [3]uint64
	uuid, meta                                                       []byte
	id                                                               string
}
type disk struct {
	v4LastDir  map[int64]uint64
	v4Guard    bool
	physMeta   *physicalReservations
	streamMode methodSet
	releases   *releaseIndex
	geometry
	rt                  f.Member
	rtSpace             ag
	rtOrder             string
	m                   f.Member
	vol                 f.Volume
	groups              []ag
	logHead, activeTail uint64
	cleanEndpoint       bool
	secondary           bool
	v4History           map[uint64][]inode
	dirPages            map[dirVersion]*history.Buffer
	dirBytes            int64
	dirLimit            bool
	leafPages           map[dirVersion]leafPage
	leafBytes           int64
	leafLimit           bool
	nodePages           map[dirVersion]leafPage
	nodeBytes           int64
	nodeLimit           bool
	nodeLog             nodeJournal
}

func detect(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	return (Driver{}).primarySB(ctx, m)
}
func (cfg Driver) primarySB(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	b, ok, e := f.Exact(ctx, m.View, 0, 512)
	if e != nil || !ok || string(b[:4]) != "XFSB" {
		return geometry{}, f.Probe{Reason: "no XFS superblock"}, e
	}
	size := int64(u16(b, 102))
	if size > 512 && size <= 32768 && pow2(size) && size <= m.Size {
		full, all, err := f.Exact(ctx, m.View, 0, size)
		if err != nil {
			return geometry{}, f.Probe{}, err
		}
		if all {
			b = full
		}
	}
	g, p, e := cfg.decodeSB(b, m.Size, false)
	if e == nil && p.Matched && p.Unsupported == "" && g.parents {
		p.Unsupported, e = g.parentCopies(ctx, m, b)
	}
	return g, p, e
}

func decodeSB(b []byte, limit int64, secondary bool) (geometry, f.Probe, error) {
	return (Driver{}).decodeSB(b, limit, secondary)
}
func (cfg Driver) decodeSB(b []byte, limit int64, secondary bool) (geometry, f.Probe, error) {
	var g geometry
	var e error
	p := f.Probe{Reason: "no XFS superblock"}
	if len(b) < 512 || string(b[:4]) != "XFSB" {
		return g, p, nil
	}
	g.uuid = bytes.Clone(b[32:48])
	g.meta = g.uuid
	g.id = hex.EncodeToString(g.uuid)
	p.VolumeID = g.id
	p.Matched = true
	p.Reason = "XFS superblock"
	bad := func(why string) (geometry, f.Probe, error) { p.Unsupported = why; return g, p, nil }
	g.v4 = cfg.v4
	g.v4Lazy = cfg.v4 && u32(b, 200)&2 != 0
	if cfg.v4 {
		if u16(b, 100)&15 != 4 {
			return bad("expected a V4 XFS superblock")
		}
	} else if u16(b, 100)&15 != 5 {
		return bad("this method requires CRC-enabled XFS v5")
	}
	g.sector = int64(u16(b, 102))
	g.block = int64(u32(b, 4))
	if !pow2(g.sector) || g.sector < 512 || g.sector > 32768 || !pow2(g.block) || g.block < g.sector || g.block > 65536 {
		return bad("unsupported sector or block geometry")
	}
	if int64(len(b)) != g.sector {
		return bad("incomplete superblock sector")
	}
	minInode := int64(512)
	if g.v4 {
		if !v4Superblock(b) {
			return bad("unsupported V4 features or sector fields")
		}
		minInode = 256
	} else if !checked(b, 224) {
		return bad("superblock checksum mismatch")
	}
	g.agblocks = int64(u32(b, 84))
	g.ags = int64(u32(b, 88))
	g.blocks = int64(u64(b, 8))
	g.inodeSize = int64(u16(b, 104))
	g.inopb = int64(u16(b, 106))
	if u16(b, 100)&0x80 != 0 {
		g.inoalign = int64(u32(b, 180))
	}
	g.inobits = uint(b[123])
	g.agbits = uint(b[124])
	if !pow2(g.inodeSize) || g.inodeSize < minInode || g.inodeSize > 2048 || g.inodeSize*g.inopb != g.block || g.inobits > 8 || 1<<g.inobits != g.inopb {
		return bad("invalid inode geometry")
	}
	if g.agblocks < 8 || g.blocks <= 0 || g.blocks > limit/g.block || g.ags <= 0 || g.ags > 65536 || g.ags != (g.blocks-1)/g.agblocks+1 || g.agbits != uint(bits.Len64(uint64(g.agblocks-1))) || g.agbits+g.inobits > 32 {
		return bad("invalid allocation group geometry")
	}
	if b[192] > 6 {
		return bad("invalid directory unit")
	}
	g.dirBlock = g.block << b[192]
	if g.dirBlock > 65536 {
		return bad("unsupported directory unit")
	}
	feature := u32(b, 216)
	g.needsRepair = !g.v4 && feature&sbNeedsRepair != 0
	if g.needsRepair && (secondary || cfg.backup || cfg.surviving || cfg.truncated || !cfg.methods.permitsRepairHints()) {
		return bad("XFS NEEDSREPAIR: this method requires an intact primary and consistent metadata")
	}
	// Only current on-disk mappings are understood on exchange-enabled
	// volumes. No pre-exchange, partially committed or deleted version
	// is inferred from the log by this path.
	g.exchange = feature&0x40 != 0
	g.parents = feature&0x80 != 0
	current := cfg.methods == currentOnly || g.parents && (cfg.methods == linkTargets || cfg.methods == userAttributes)
	if g.exchange && (secondary || !current || g.v4 || g.needsRepair || feature&1 == 0) {
		return bad("XFS range exchange requires a current-only method and an intact V5 primary")
	}
	if g.parents && (secondary || !current || g.v4 || g.needsRepair || feature&1 == 0 || cfg.backup || cfg.surviving || cfg.truncated) {
		return bad("XFS parent pointers require a current-only method and an intact V5 primary")
	}
	if feature&^uint32(0xff) != 0 || u32(b, 220) != 0 || b[126] != 0 && (!secondary || b[126] != 1) {
		return bad("unknown incompatible features or incomplete format")
	}
	// This release proof understands FINOBT and INOBTCNT, not
	// reverse mappings, shared extents or unknown read-only features.
	g.rmap = !g.v4 && u32(b, 212)&2 != 0
	g.reflink = !g.v4 && u32(b, 212)&4 != 0
	g.plainRelease = !g.v4 && g.sector == 512 && u32(b, 212)&^uint32(9) == 0
	g.wideRelease = !g.v4 && g.sector == 4096 && g.block == 4096 && b[193] == 12 && u16(b, 194) == 4096 && u32(b, 196) == 4096 && u32(b, 212)&^uint32(15) == 0
	g.ftype = feature&1 != 0
	if g.v4 {
		g.ftype = u32(b, 200)&0x200 != 0
	}
	g.sparse = feature&2 != 0
	// Split unlink and related retirement paths use this profile. The released-chunk
	// and physical search methods still require their own layouts.
	g.aliasRelease = !g.v4 && g.reflink && g.sector == 512 && g.inodeSize == 512 &&
		u32(b, 212)&^uint32(15) == 0 && (g.block == 4096 || g.narrowCluster())
	if feature&4 != 0 {
		g.meta = bytes.Clone(b[248:264])
	}
	root, rbm, rsum := u64(b, 56), u64(b, 64), u64(b, 72)
	g.root = root
	g.rbm = rbm
	g.rsum = rsum
	if !g.parseRT(b) {
		return bad("invalid classic XFS realtime geometry")
	}
	g.quotas = [3]uint64{u64(b, 160), u64(b, 168), u64(b, 232)}
	if secondary && root == math.MaxUint64 {
		g.root = 0
	} else if _, e = g.inodeOffset(root); e != nil || secondary && root == 0 {
		return bad("invalid root inode")
	}
	g.logblocks = int64(u32(b, 96))
	if g.logblocks == 0 {
		return bad("empty XFS log")
	}
	g.external = u64(b, 48) == 0
	if !g.external {
		g.logstart, e = g.physical(u64(b, 48), g.logblocks)
		if e != nil {
			return bad("invalid internal log")
		}
	}
	p.BlockSize = g.block
	p.Reason = "XFS v5 with valid CRC32C and bounded allocation groups"
	if g.needsRepair {
		p.Reason = repairFinding().Reason
	}
	if g.exchange {
		if g.rtBlocks != 0 || g.external || !g.rmap || !g.reflink || u32(b, 212)&^uint32(15) != 0 {
			return bad("XFS range exchange requires an internal log, reverse mapping and reference counts on a data-only volume")
		}
		p.Reason = "exchange-enabled XFS v5 primary; only current files after verified clean unmount"
	}
	if g.parents {
		if g.rtBlocks != 0 || g.external || !g.rmap || !g.reflink || u32(b, 212)&^uint32(15) != 0 || g.ags < 3 || u16(b, 176) != 0 || u32(b, 208) != 0 {
			return bad("XFS parent pointers require at least three data groups, internal log, reverse mapping and reference counts")
		}
		p.Reason = "XFS v5 parent pointers, checked geometry, current objects after clean unmount"
		if g.exchange {
			p.Reason += ", exchange enabled"
		}
	}
	if g.v4 {
		if g.external || g.rtBlocks != 0 || g.ags < 3 {
			return bad("V4 requires internal log and three data groups")
		}
		p.Reason = "XFS v4 sector, lacks metadata CRCs and needs independent checks"
	}
	return g, p, nil
}
func (cfg Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := primary(v)
	if e != nil {
		return f.Probe{}, e
	}
	g, p, e := cfg.geometryFor(ctx, v, m)
	if _, attached := externalMember(v); attached && p.Matched && p.Unsupported == "" && !g.external {
		p.Unsupported = "extra XFS log member supplied for an internal log"
	}
	if _, attached := rtMember(v); attached && p.Matched && p.Unsupported == "" && g.rtBlocks == 0 {
		p.Unsupported = "extra XFS realtime member supplied for a data-only volume"
	}
	return p, e
}
func (g geometry) agSize(a int64) int64 { return min(g.agblocks, g.blocks-a*g.agblocks) }
func (g geometry) physical(fsb uint64, length int64) (int64, error) {
	group := fsb >> g.agbits
	rel := int64(fsb & ((1 << g.agbits) - 1))
	if group >= uint64(g.ags) || length < 1 || rel > g.agSize(int64(group))-length {
		return 0, f.ErrRange
	}
	return int64(group)*g.agblocks + rel, nil
}
func (g geometry) inodeOffset(n uint64) (int64, error) {
	block, e := g.physical(n>>g.inobits, 1)
	if e != nil {
		return 0, e
	}
	offset := block*g.block + int64(n&uint64(g.inopb-1))*g.inodeSize
	if offset < 0 || offset > math.MaxInt64-g.inodeSize {
		return 0, f.ErrRange
	}
	return offset, nil
}
func (d *disk) read(ctx context.Context, off, n int64) ([]byte, error) {
	b, ok, e := f.Exact(ctx, d.m.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
func (d *disk) where(no uint64) string { return fmt.Sprintf("%s/%d", d.id, no) }
