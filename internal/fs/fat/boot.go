// Package fat decodes the classic FAT family from bounded, read-only views.
// Its shared scanner is independent of packed table widths and name encoding.
package fat

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct{}

func (Driver) Spec() f.Spec         { return f.Spec{Name: "fat", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true, Deleted: true} }

var le = binary.LittleEndian

func u16(b []byte, at int) uint16 { return le.Uint16(b[at:]) }
func u32(b []byte, at int) uint32 { return le.Uint32(b[at:]) }

type volume struct {
	ex                   *extended
	member               f.Member
	id                   string
	bits                 int
	grid                 c.Grid
	fixed                f.Span
	root                 uint64
	copies               []*c.Table
	discarded, divergent int
}

func classic(ctx context.Context, v f.Volume) (*volume, f.Probe, error) {
	var p f.Probe
	p.Reason = "no valid FAT boot region"
	m, err := v.Single()
	if err != nil {
		return nil, p, err
	}
	b, ok, err := f.Exact(ctx, m.View, 0, 512)
	if err != nil || !ok {
		return nil, p, err
	}
	if (b[0] != 0xeb && b[0] != 0xe9) || u16(b, 510) != 0xaa55 || string(b[3:11]) == "EXFAT   " || string(b[3:11]) == "NTFS    " {
		return nil, p, nil
	}
	sector := int64(u16(b, 11))
	per := int64(b[13])
	reserved, copies, rootEntries := int64(u16(b, 14)), int64(b[16]), int64(u16(b, 17))
	if sector < 512 || sector > 4096 || sector&(sector-1) != 0 || per == 0 || per > 128 || per&(per-1) != 0 || per*sector > 65536 || reserved < 1 || copies < 1 || copies > 2 || b[21] != 0xf0 && b[21] < 0xf8 {
		return nil, p, nil
	}
	total := int64(u16(b, 19))
	if total == 0 {
		total = int64(u32(b, 32))
	} else if u32(b, 32) != 0 {
		return nil, p, nil
	}
	length := int64(u16(b, 22))
	extended := length == 0
	if extended {
		length = int64(u32(b, 36))
	}
	rootFirst := (reserved + copies*length) * sector
	first := reserved + copies*length + (rootEntries*32+sector-1)/sector
	if length == 0 || total <= first || total > m.Size/sector {
		return nil, p, nil
	}
	count := (total - first) / per
	if count == 0 || count > 0x0ffffff5 {
		return nil, p, nil
	}
	bits := 12
	if count >= 65525 {
		bits = 32
	} else if count >= 4085 {
		bits = 16
	}
	if extended != (bits == 32) || (rootEntries == 0) != extended || (count+2)*int64(bits) > length*sector*8 {
		return nil, p, nil
	}
	g := c.Grid{First: 2, Area: f.Span{Offset: first * sector, Length: count * per * sector}, Unit: per * sector}
	d := &volume{member: m, bits: bits, grid: g}
	active := -1
	serial := u32(b, 39)
	if extended {
		serial = u32(b, 67)
		flags := u16(b, 40)
		if u16(b, 42) != 0 || flags&0xff70 != 0 {
			return nil, p, nil
		}
		if flags&0x80 != 0 {
			active = int(flags & 15)
			if active >= int(copies) {
				return nil, p, nil
			}
		}
		d.root = uint64(u32(b, 44))
		if _, e := g.Range(d.root, 1); e != nil || d.root >= 0xffffff0 {
			return nil, p, nil
		}
	} else {
		d.fixed = f.Span{Offset: rootFirst, Length: rootEntries * 32}
	}
	digest := sha256.Sum256(b[:90])
	d.id = fmt.Sprintf("fat%d-%08x-%x", bits, serial, digest[:8])
	p = f.Probe{Matched: true, VolumeID: d.id, BlockSize: g.Unit, Reason: fmt.Sprintf("FAT%d, %d data clusters, %d copies, active selector %d", bits, count, copies, active)}
	for i := 0; i < int(copies); i++ {
		if active >= 0 && active != i {
			continue
		}
		area := f.Span{Offset: (reserved + int64(i)*length) * sector, Length: length * sector}
		t, err := c.NewTable(m.View, area, bits, c.LSB0)
		if err != nil {
			return nil, p, err
		}
		valid, err := d.header(ctx, t, b[21])
		if err != nil {
			return nil, p, err
		}
		if !valid {
			d.discarded++
			continue
		}
		d.copies = append(d.copies, t)
	}
	if len(d.copies) == 0 {
		p.Unsupported = "no readable FAT with valid media and reserved entries"
	}
	return d, p, nil
}
func (d *volume) mask() uint64 {
	if d.bits == 32 {
		return 0x0fffffff
	}
	return 1<<uint(d.bits) - 1
}
func (d *volume) header(ctx context.Context, t *c.Table, media byte) (bool, error) {
	for i := uint64(0); i < 2; i++ {
		n, err := t.At(ctx, i)
		if errors.Is(err, f.ErrGap) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		mask := d.mask()
		want := mask
		if i == 0 {
			want = mask&^255 | uint64(media)
		} else if d.bits != 12 {
			// The high two status bits encode the shutdown/error flags.
			mask >>= 2
			want = mask
		}
		if n&mask != want {
			return false, nil
		}
	}
	return true, nil
}

func (d *volume) classicLink(n uint64) c.Link {
	mask := d.mask()
	n &= mask
	switch {
	case n == 0:
		return c.Link{Status: c.Free}
	case n == mask-8:
		return c.Link{Status: c.Bad}
	case n >= mask-7:
		return c.Link{Status: c.End}
	case n < 2 || n >= mask-15:
		return c.Link{Status: c.Reserved}
	default:
		return c.Link{Status: c.Next, Target: n}
	}
}
func (d *volume) lookup(ctx context.Context, id uint64) (c.Link, error) {
	if d.ex != nil {
		return d.exLink(ctx, id)
	}
	var got c.Link
	for _, table := range d.copies {
		raw, err := table.At(ctx, id)
		if errors.Is(err, f.ErrGap) {
			d.discarded++
			continue
		}
		if err != nil {
			return c.Link{}, err
		}
		v := d.classicLink(raw)
		if got.Status != "" && v != got {
			d.divergent++
			return c.Link{Status: c.Conflict}, nil
		}
		got = v
	}
	if got.Status == "" {
		got.Status = c.Gap
	}
	return got, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := classic(ctx, v)
	return p, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, current, e := classic(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || current != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	return d.scan(ctx)
}
