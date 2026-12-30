// Package ext4 reads an unmounted filesystem through the public driver API.
// It never asks the kernel to mount, replay, repair or allocate anything.
package ext4

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct {
	scanAllocated bool
	leafEvidence  bool
	fastCommit    bool
	replayAt      *uint32
	replayed      bool
	emptyOnly     bool
	replay        bool
	target        *extentTarget
	methods       methodSet
	backup        bool
	recoverGDT    bool
}

func (Driver) Spec() f.Spec { return f.Spec{Name: "ext4", Version: "39"} }

var le = binary.LittleEndian
var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func u16(b []byte, o int) uint16          { return le.Uint16(b[o:]) }
func u32(b []byte, o int) uint32          { return le.Uint32(b[o:]) }
func rawCRC(seed uint32, b []byte) uint32 { return ^crc32.Update(^seed, castagnoli, b) }
func numbered(seed uint32, n uint32) uint32 {
	var w [4]byte
	le.PutUint32(w[:], n)
	return rawCRC(seed, w[:])
}

type geometry struct {
	extentMaps                                                                      bool
	hugeEnabled, wideAddress                                                        bool
	creatorOS                                                                       uint32
	placement                                                                       superPlacement
	tablesBackup                                                                    *tableGeometry
	legacyGDT                                                                       bool
	gdtSeed                                                                         uint16
	journalUUID                                                                     [16]byte
	orphanFile, lastOrphan                                                          uint32
	orphanPresent                                                                   bool
	journalInode                                                                    uint32
	id                                                                              string
	block, blocks, first, bpg, ipg, inodes, inodeSize, firstInode, descSize, groups int64
	seed                                                                            uint32
	metadata, filetype, inlineData, largeDir                                        bool
	reserved                                                                        []uint32
}
type group struct {
	blockMap, inodeMap, table int64
	flags                     uint16
	blockCRC, inodeCRC        uint32
	invalid                   bool
}
type disk struct {
	system          []systemRange
	directoryBlocks map[uint64]dirLocation
	// A private, transient copy used only to locate inode 8 before current
	// descriptor checksums are available. Never attached to a serving scanner.
	locatingJournal bool
	tables          []int64
	geometry
	member         f.Member
	groupsData     []group
	cache          map[int64][]byte
	reservedBlocks map[int64]bool
}

const (
	inlineFlag    = 0x10000000
	extentFlag    = 0x80000
	encryptedFlag = 0x800
	eaInodeFlag   = 0x200000
	modeFile      = 0x8000
	modeDir       = 0x4000
)

type inode struct {
	num                     uint32
	loc                     int64
	size                    int64
	gen, flags, dtime, seed uint32
	links, kind             uint16
	bytes                   []byte
	deleted                 bool
}

func geometryOf(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	var g geometry
	p := f.Probe{Reason: "no complete ext superblock"}
	b, ok, e := f.Exact(ctx, m.View, 1024, 1024)
	if e != nil || !ok || u16(b, 56) != 0xef53 {
		return g, p, e
	}
	return decodeSuper(b, m.Size)
}

func decodeSuper(b []byte, limit int64) (geometry, f.Probe, error) {
	return decodeExt(b, limit, false)
}

// Clustered bitmaps are only supported for a separately authorized
// allocation witness. Ordinary metadata walkers still use block units.
func decodeExt(b []byte, limit int64, allocationOnly bool) (geometry, f.Probe, error) {
	return decodeState(b, limit, allocationOnly, false, false, false)
}
func decodeState(b []byte, limit int64, allocationOnly, recovery, fast, replayed bool) (geometry, f.Probe, error) {
	var g geometry
	p := f.Probe{Reason: "no complete ext superblock"}
	if len(b) != 1024 || u16(b, 56) != 0xef53 {
		return g, p, nil
	}
	g.id = hex.EncodeToString(b[104:120])
	if u32(b, 92)&4 != 0 {
		g.journalInode = u32(b, 224)
		copy(g.journalUUID[:], b[208:224])
	}
	p.Matched = true
	p.VolumeID = g.id
	p.Reason = "ext magic and bounded geometry"
	unsupported := func(reason string) (geometry, f.Probe, error) {
		p.Reason = "ext signature"
		p.Unsupported = reason
		return g, p, nil
	}
	incompat, ro := u32(b, 96), u32(b, 100)
	g.creatorOS = u32(b, 72)
	g.hugeEnabled = ro&8 != 0
	g.extentMaps = incompat&0x40 != 0
	g.wideAddress = incompat&0x80 != 0
	g.metadata = ro&0x400 != 0
	if g.metadata {
		if b[0x175] != 1 {
			return unsupported("unknown metadata checksum type")
		}
		if rawCRC(math.MaxUint32, b[:1020]) != u32(b, 1020) {
			return unsupported("superblock CRC32C mismatch")
		}
		g.seed = rawCRC(math.MaxUint32, b[104:120])
		if incompat&0x2000 != 0 {
			g.seed = u32(b, 0x270)
		}
	}
	if recovery {
		// Some committed superblock images carry a previous filesystem error.
		// Only the verified overlay can report it; never relax source admission.
		recordedError := fast && replayed && u16(b, 58) == 3 && u32(b, 0x194) != 0
		internal := g.journalInode == 8 && g.journalUUID == ([16]byte{}) && u32(b, 228) == 0
		external := !fast && g.journalInode == 0 && g.journalUUID != ([16]byte{}) && u32(b, 228) != 0
		if !g.metadata || incompat&4 == 0 || (!internal && !external) || (u16(b, 58)&3 != 1 && !recordedError) || (u32(b, 92)&0x400 != 0) != fast || u32(b, 100)&0x100 != 0 {
			if fast {
				return unsupported("requires checked ext4 metadata and a pending internal journal with fast commit")
			}
			return unsupported("requires checked ext4 metadata and a pending journal without fast commit")
		}
		incompat &^= 4
		p.Reason = "ext4 internal journal requires explicit read-only recovery"
		if external {
			p.Reason = "ext4 external journal requires a separate verified device"
		}
	}
	if incompat&^uint32(0x2|0x40|0x80|0x100|0x200|0x400|0x2000|0x4000|0x8000|0x10000|0x20000) != 0 {
		return unsupported(fmt.Sprintf("incompatible flags %#x, including recovery-required or nonstandard layouts", incompat))
	}
	ratio := int64(1)
	if ro&0x200 != 0 {
		if !allocationOnly || !g.metadata || incompat&0x40 == 0 || u32(b, 24) > 6 || u32(b, 28) <= u32(b, 24) || u32(b, 28) > 15 {
			return unsupported("bigalloc")
		}
		ratio = 1 << (u32(b, 28) - u32(b, 24))
		if int64(u32(b, 36))*ratio != int64(u32(b, 32)) {
			return unsupported("cluster geometry")
		}
	}
	g.lastOrphan = u32(b, 0xe8)
	g.orphanPresent = ro&0x10000 != 0
	if u32(b, 92)&0x1000 != 0 {
		g.orphanFile = u32(b, 0x280)
	}
	if g.orphanPresent && g.orphanFile == 0 {
		return unsupported("orphan list without backing inode")
	}
	if (g.orphanPresent || g.lastOrphan != 0) && u16(b, 58)&3 != 1 {
		return unsupported("unclean orphan metadata requires replay")
	}
	if !g.metadata && ro&0x10 != 0 {
		g.legacyGDT = true
		g.gdtSeed = f.CRC16IBM(0xffff, b[104:120])
		p.Reason = "ext geometry with legacy group descriptor CRC16"
	}
	if u32(b, 24) > 6 {
		return unsupported("unsupported block size")
	}
	g.block = 1024 << u32(b, 24)
	p.BlockSize = g.block
	g.filetype = incompat&2 != 0
	g.largeDir = incompat&0x4000 != 0
	g.inlineData = incompat&0x8000 != 0
	g.blocks = int64(u32(b, 4))
	g.descSize = 32
	if incompat&0x80 != 0 {
		high := int64(u32(b, 0x150))
		if high > math.MaxInt64>>32 {
			return unsupported("block count overflow")
		}
		g.blocks |= high << 32
		g.descSize = int64(u16(b, 254))
		if g.descSize < 64 || g.descSize > g.block || g.block%g.descSize != 0 {
			return unsupported("unsupported group descriptor size")
		}
	}
	g.inodes = int64(u32(b, 0))
	g.first = int64(u32(b, 20))
	g.bpg = int64(u32(b, 32))
	g.ipg = int64(u32(b, 40))
	g.inodeSize = int64(u16(b, 88))
	g.firstInode = int64(u32(b, 84))
	if u32(b, 76) == 0 {
		g.inodeSize = 128
		g.firstInode = 11
	}
	if g.first > 1 || (g.first == 1) != (g.block == 1024) || g.blocks <= g.first || g.blocks > limit/g.block {
		return unsupported("block range outside view")
	}
	if g.inodeSize < 128 || g.inodeSize > g.block || g.block%g.inodeSize != 0 || g.firstInode < 11 || g.inodes < g.firstInode {
		return unsupported("invalid inode geometry")
	}
	if g.bpg < 8 || g.ipg < 8 || g.bpg > 8*g.block*ratio || g.ipg > 8*g.block || g.bpg%8 != 0 || g.ipg%8 != 0 {
		return unsupported("invalid bitmap geometry")
	}
	g.groups = (g.blocks-g.first-1)/g.bpg + 1
	if g.groups > 262144 || g.inodes > g.groups*g.ipg || g.groups*g.descSize > 16<<20 {
		return unsupported("group table exceeds supported geometry")
	}
	g.placement = placement(b)
	if recovery {
		g.tablesBackup = &tableGeometry{slots: map[int64]bool{0: true}, reserved: int64(u16(b, 206))}
		for i := int64(1); i < g.groups; i++ {
			if backupGroup(i, g, b) {
				g.tablesBackup.slots[i] = true
			}
		}
	}
	for _, pos := range []int{224, 576, 580, 0x26c, 0x280} {
		if n := u32(b, pos); n > 0 {
			g.reserved = append(g.reserved, n)
		}
	}
	return g, p, nil
}
func (cfg Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := dataMember(v)
	if e != nil {
		return f.Probe{}, e
	}
	if cfg.backup {
		if len(v.Members()) != 1 {
			return f.Probe{Reason: "secondary geometry requires one ext4 data volume"}, nil
		}
		_, p, e := cfg.checkSecondary(ctx, m, 0, nil)
		return p, e
	}
	if cfg.replay {
		_, p, e := replayGeometry(ctx, m, cfg.fastCommit, cfg.replayed)
		return p, e
	}
	_, p, e := geometryOf(ctx, m)
	return p, e
}
func openDisk(ctx context.Context, m f.Member, p f.Probe) (*disk, error) {
	return (Driver{}).readDisk(ctx, m, p, 0)
}
func (cfg Driver) readDisk(ctx context.Context, m f.Member, p f.Probe, at int64) (*disk, error) {
	var g geometry
	var current f.Probe
	var e error
	if cfg.backup {
		g, current, e = cfg.checkSecondary(ctx, m, at, nil)
	} else if cfg.replay {
		g, current, e = replayGeometry(ctx, m, cfg.fastCommit, cfg.replayed)
	} else {
		g, current, e = geometryOf(ctx, m)
	}
	if e != nil {
		return nil, e
	}
	if !p.Matched || current != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	d := &disk{geometry: g, member: m, cache: make(map[int64][]byte), reservedBlocks: make(map[int64]bool)}
	if cfg.recoverGDT {
		return d, nil
	}
	offset := (g.first + 1) * g.block
	buf, ok, e := f.Exact(ctx, m.View, offset, g.groups*g.descSize)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	rows := make([]group, g.groups)
	for i := int64(0); i < g.groups; i++ {
		rows[i], _ = g.descriptor(i, buf[i*g.descSize:(i+1)*g.descSize])
	}
	if cfg.replay && !d.tableRanges(rows) {
		return nil, fmt.Errorf("overlapping group metadata: %w", f.ErrCorrupt)
	}
	d.installGroups(rows)
	return d, nil
}

// The second return value distinguishes a checksummed but impossible
// location from a corrupt row. A checked conflict is never voted away.
func (g geometry) descriptor(i int64, b []byte) (group, bool) {
	if i < 0 || i >= g.groups || int64(len(b)) != g.descSize || g.descSize < 32 {
		return group{invalid: true}, false
	}
	tableBlocks := (g.ipg*g.inodeSize + g.block - 1) / g.block
	grp := group{blockMap: int64(u32(b, 0)), inodeMap: int64(u32(b, 4)), table: int64(u32(b, 8)), flags: u16(b, 18), blockCRC: uint32(u16(b, 24)), inodeCRC: uint32(u16(b, 26))}
	if g.descSize >= 64 {
		grp.blockMap |= int64(u32(b, 32)) << 32
		grp.inodeMap |= int64(u32(b, 36)) << 32
		grp.table |= int64(u32(b, 40)) << 32
		grp.blockCRC |= uint32(u16(b, 56)) << 16
		grp.inodeCRC |= uint32(u16(b, 58)) << 16
	}
	if g.metadata {
		sum := rawCRC(numbered(g.seed, uint32(i)), b[:30])
		sum = rawCRC(sum, []byte{0, 0})
		grp.invalid = uint16(rawCRC(sum, b[32:])) != u16(b, 30)
	} else if g.legacyGDT {
		// gdt_csum omits bg_checksum entirely. metadata_csum above
		// includes two zero bytes. Do not let one authorize the other.
		var groupNumber [4]byte
		le.PutUint32(groupNumber[:], uint32(i))
		sum := f.CRC16IBM(g.gdtSeed, groupNumber[:])
		sum = f.CRC16IBM(sum, b[:30])
		grp.invalid = f.CRC16IBM(sum, b[32:]) != u16(b, 30)
	} else {
		grp.flags = 0
	}
	checked := (g.metadata || g.legacyGDT) && !grp.invalid
	if grp.blockMap <= 0 || grp.blockMap >= g.blocks || grp.inodeMap <= 0 || grp.inodeMap >= g.blocks || grp.table <= 0 || grp.table > g.blocks-tableBlocks || grp.inodeMap == grp.blockMap {
		grp.invalid = true
	}

	return grp, checked
}

func (d *disk) installGroups(rows []group) {
	d.groupsData = rows
	d.tables = nil
	clear(d.reservedBlocks)
	d.directoryBlocks = nil
	d.system = nil
	clear(d.cache)
	for _, grp := range rows {
		if !grp.invalid {
			d.tables = append(d.tables, grp.table)
			d.reservedBlocks[grp.inodeMap] = true
			d.reservedBlocks[grp.blockMap] = true
		}
	}
	sort.Slice(d.tables, func(i, j int) bool { return d.tables[i] < d.tables[j] })
}

func (d *disk) read(ctx context.Context, off, n int64) ([]byte, error) {
	b, ok, e := f.Exact(ctx, d.member.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
func (d *disk) allocation(ctx context.Context, groupID, index int64, ino bool) (bool, error) {
	if groupID < 0 || groupID >= d.groups {
		return false, f.ErrRange
	}
	g := d.groupsData[groupID]
	if g.invalid {
		return false, f.ErrCorrupt
	}
	block, n, crc, flag := g.blockMap, d.bpg, g.blockCRC, uint16(2)
	if ino {
		block, n, crc, flag = g.inodeMap, d.ipg, g.inodeCRC, 1
	}
	if index < 0 || index >= n {
		return false, f.ErrRange
	}
	if g.flags&flag != 0 {
		return false, f.ErrGap
	}
	key := groupID * 2
	if ino {
		key++
	}
	bits, found := d.cache[key]
	if !found {
		var err error
		bits, err = d.read(ctx, block*d.block, n/8)
		if err != nil {
			return false, err
		}
		if d.metadata {
			got := rawCRC(d.seed, bits)
			if d.descSize < 64 {
				got &= 0xffff
			}
			if got != crc {
				return false, fmt.Errorf("%w: allocation bitmap checksum", f.ErrCorrupt)
			}
		}
		if len(d.cache) >= 512 {
			clear(d.cache)
		}
		d.cache[key] = bits
	}
	return bits[index/8]&(1<<uint(index%8)) != 0, nil
}
func (d *disk) blockUsed(ctx context.Context, no int64) (bool, error) {
	if no < d.first || no >= d.blocks || no == 0 {
		return false, f.ErrRange
	}
	x := no - d.first
	return d.allocation(ctx, x/d.bpg, x%d.bpg, false)
}
func (d *disk) inodeAt(ctx context.Context, n int64) (inode, error) {
	if n < 1 || n > d.inodes {
		return inode{}, f.ErrRange
	}
	g, i := (n-1)/d.ipg, (n-1)%d.ipg
	if d.groupsData[g].invalid {
		return inode{}, f.ErrCorrupt
	}
	off := d.groupsData[g].table*d.block + i*d.inodeSize
	b, e := d.read(ctx, off, d.inodeSize)
	if e != nil {
		return inode{}, e
	}
	return d.decodeInode(n, off, b)
}
func inodeHeader(n, off int64, b []byte) inode {
	return inode{num: uint32(n), loc: off, kind: u16(b, 0) & 0xf000, links: u16(b, 26), dtime: u32(b, 20), flags: u32(b, 32), gen: u32(b, 100), bytes: b}
}
func (d *disk) decodeInode(n, off int64, b []byte) (inode, error) {
	in := inodeHeader(n, off, b)
	if in.kind != modeFile && in.kind != modeDir {
		return in, nil
	}
	in.size = int64(u32(b, 4)) | int64(u32(b, 108))<<32
	if in.size < 0 {
		return inode{}, f.ErrCorrupt
	}
	return d.checkedInode(in)
}

// Layer readers also have to check non-regular masking objects.
func (d *disk) checkedInode(in inode) (inode, error) {
	b := in.bytes
	if d.metadata {
		in.seed = numbered(numbered(d.seed, in.num), in.gen)
		want := uint32(u16(b, 124))
		high := len(b) >= 132 && u16(b, 128) >= 4
		scratch := append([]byte(nil), b...)
		clear(scratch[124:126])
		if high {
			want |= uint32(u16(b, 130)) << 16
			clear(scratch[130:132])
		}
		got := rawCRC(in.seed, scratch)
		if !high {
			got &= 0xffff
		}
		if got != want {
			return inode{}, fmt.Errorf("%w: inode checksum", f.ErrCorrupt)
		}
	}
	return in, nil
}
func isolated(e error) bool {
	return errors.Is(e, f.ErrGap) || errors.Is(e, f.ErrCorrupt) || errors.Is(e, f.ErrRange)
}
