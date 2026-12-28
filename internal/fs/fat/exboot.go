package fat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/zorrozou/dre/pkg/names"
	"math/bits"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type ExFAT struct{}

func (ExFAT) Spec() f.Spec         { return f.Spec{Name: "exfat", Version: "3"} }
func (ExFAT) Features() f.Features { return f.Features{Live: true, Deleted: true} }

type extended struct {
	padding  f.Span
	active   int
	count    int
	problems []string
	bitmap   *c.Table
	upcase   []uint16
	order    names.Order
}

func u64(b []byte, i int) uint64 { return le.Uint64(b[i:]) }
func exSum(b []byte, boot bool) uint32 {
	var v uint32
	for i, octet := range b {
		if boot && (i == 106 || i == 107 || i == 112) {
			continue
		}
		v = bits.RotateLeft32(v, -1) + uint32(octet)
	}
	return v
}

func exHeader(b []byte, sector int64) bool {
	if sector < 512 || sector > 4096 || int64(len(b)) != sector*12 || !bytes.Equal(b[:11], []byte("\xeb\x76\x90EXFAT   ")) || u16(b, 510) != 0xaa55 || b[108] < 9 || b[108] > 12 || sector != int64(1)<<b[108] {
		return false
	}
	for _, ch := range b[11:64] {
		if ch != 0 {
			return false
		}
	}
	for n := 2; n <= 9; n++ {
		if u32(b, n*int(sector)-4) != 0xaa550000 {
			return false
		}
	}
	checksum := exSum(b[:11*sector], true)
	for i := int(11 * sector); i < len(b); i += 4 {
		if u32(b, i) != checksum {
			return false
		}
	}
	return true
}

type bootPair struct {
	sector       int64
	main, backup []byte
}

func exBoot(ctx context.Context, v f.Volume) (*volume, f.Probe, error) {
	p := f.Probe{Reason: "no validated exFAT main or backup boot region"}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	var good []bootPair
	for sector := int64(512); sector <= 4096; sector *= 2 {
		pair := bootPair{sector: sector}
		for i := int64(0); i < 2; i++ {
			start := i * 12 * sector
			tag, ok, err := f.Exact(ctx, m.View, start, 120)
			if err != nil {
				return nil, p, err
			}
			if !ok || string(tag[3:11]) != "EXFAT   " || tag[108] > 12 || sector != int64(1)<<tag[108] {
				continue
			}
			region, ok, err := f.Exact(ctx, m.View, start, 12*sector)
			if err != nil {
				return nil, p, err
			}
			if !ok || !exHeader(region, sector) {
				continue
			}
			if i == 0 {
				pair.main = region
			} else {
				pair.backup = region
			}
		}
		if pair.main != nil || pair.backup != nil {
			good = append(good, pair)
		}
	}
	if len(good) == 0 {
		return nil, p, nil
	}
	pair := good[0]
	b := pair.main
	ex := &extended{}
	if b == nil {
		b = pair.backup
		ex.problems = append(ex.problems, "main boot region invalid, using backup")
	}
	id := sha256.Sum256(b[:106])
	p = f.Probe{Matched: true, VolumeID: fmt.Sprintf("exfat-%08x-%x", u32(b, 100), id[:8]), Reason: "exFAT boot checksum verified"}
	reject := func(why string) (*volume, f.Probe, error) { p.Unsupported = why; return nil, p, nil }
	if len(good) > 1 {
		return reject("incompatible exFAT boot geometries")
	}
	if pair.backup == nil {
		ex.problems = append(ex.problems, "backup boot region unavailable")
	} else if pair.main != nil && (!bytes.Equal(b[64:106], pair.backup[64:106]) || !bytes.Equal(b[108:112], pair.backup[108:112])) {
		return reject("verified exFAT geometry or identity copies disagree")
	}
	if u16(b, 104) != 0x100 || b[109] > 25-b[108] || (b[110] != 1 && b[110] != 2) {
		return reject("unsupported exFAT revision, cluster size or FAT count")
	}
	ex.count = int(b[110])
	if pair.main == nil && ex.count != 1 {
		return reject("backup cannot select the active transactional FAT")
	}
	if pair.main != nil {
		flags := u16(b, 106)
		ex.active = int(flags & 1)
		if flags&0xfff0 != 0 || ex.active >= ex.count {
			return reject("invalid exFAT volume flags")
		}
		if flags&6 != 0 {
			ex.problems = append(ex.problems, "volume dirty or media failure flag set")
		}
	}
	sectors := int64(u64(b, 72))
	sector := pair.sector
	fat, tableSectors, heap, count := int64(u32(b, 80)), int64(u32(b, 84)), int64(u32(b, 88)), int64(u32(b, 92))
	per := int64(1) << b[109]
	if sectors <= 0 || sectors > m.Size/sector || fat < 24 || tableSectors*sector < (count+2)*4 || fat+int64(ex.count)*tableSectors > heap || heap >= sectors || count < 1 || count > 0xfffffff5 || count != min((sectors-heap)/per, 0xfffffff5) {
		return reject("invalid exFAT table or cluster heap geometry")
	}
	grid := c.Grid{First: 2, Area: f.Span{Offset: heap * sector, Length: count * per * sector}, Unit: per * sector}
	if end := (fat + int64(ex.count)*tableSectors) * sector; end < heap*sector && pair.main != nil && pair.backup != nil && u16(pair.main, 106) == 0 && u16(pair.backup, 106) == 0 {
		ex.padding = f.Span{Offset: end, Length: heap*sector - end}
	}
	root := uint64(u32(b, 96))
	if _, err := grid.Range(root, 1); err != nil {
		return reject("invalid exFAT root directory cluster")
	}
	area := f.Span{Offset: (fat + int64(ex.active)*tableSectors) * sector, Length: tableSectors * sector}
	table, e := c.NewTable(m.View, area, 32, c.LSB0)
	if e != nil {
		return nil, p, e
	}
	for i, word := range []uint64{0xfffffff8, 0xffffffff} {
		n, err := table.At(ctx, uint64(i))
		if err == f.ErrGap || err == nil && n != word {
			return reject("exFAT reserved entries damaged")
		}
		if err != nil {
			return nil, p, err
		}
	}
	d := &volume{member: m, id: p.VolumeID, bits: 32, grid: grid, root: root, copies: []*c.Table{table}, ex: ex}
	p.BlockSize = grid.Unit
	p.Reason = fmt.Sprintf("exFAT 1.0, %d clusters, active FAT %d, boot checksum verified", count, ex.active)
	return d, p, nil
}
func (d *volume) exLink(ctx context.Context, id uint64) (c.Link, error) {
	n, err := d.copies[0].At(ctx, id)
	if err != nil {
		return c.Link{}, err
	}
	switch n {
	case 0xffffffff:
		return c.Link{Status: c.End}, nil
	case 0xfffffff7:
		return c.Link{Status: c.Bad}, nil
	case 0:
		return c.Link{Status: c.Free}, nil
	}
	if n < 2 || n > d.grid.Count()+1 {
		return c.Link{Status: c.Reserved}, nil
	}
	return c.Link{Status: c.Next, Target: n}, nil
}
func (ExFAT) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := exBoot(ctx, v)
	return p, e
}
func (ExFAT) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, current, e := exBoot(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || current != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	return d.scan(ctx)
}
