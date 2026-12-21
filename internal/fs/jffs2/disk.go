// Package jffs2 reads an offline JFFS2 main-area image. It never opens
// MTD devices or infers erase geometry or ECC from a raw NAND dump.
package jffs2

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	dirent   = 0xe001
	inode    = 0xe002
	marker   = 0x2003
	padding  = 0x2004
	accurate = 0x2000
	maxNodes = 1 << 17
	maxSize  = 512 << 20
)

type Driver struct{}

func (Driver) Spec() f.Spec { return f.Spec{Name: "jffs2", Version: "2"} }
func (Driver) Features() f.Features {
	return f.Features{Live: true, Deleted: true, Codecs: []string{"lzo1x", "rtime", "zlib"}}
}

type disk struct {
	m       f.Member
	id      string
	order   binary.ByteOrder
	files   map[uint32]*file
	entries []entry
}
type head struct {
	kind     uint16
	size     int64
	obsolete bool
}

func checksum(data []byte) uint32             { return ^crc32.Update(^uint32(0), crc32.IEEETable, data) }
func (d *disk) u32(data []byte, i int) uint32 { return d.order.Uint32(data[i:]) }

// Obsoletion can clear one bit without rewriting the header CRC.
func (d *disk) header(b []byte, remaining int64) (head, bool) {
	if len(b) < 12 || d.order.Uint16(b) != 0x1985 {
		return head{}, false
	}
	raw := d.order.Uint16(b[2:])
	h := head{raw | accurate, int64(d.u32(b, 4)), raw&accurate == 0}
	fixed := [8]byte(b[:8])
	d.order.PutUint16(fixed[2:], h.kind)
	if checksum(fixed[:]) != d.u32(b, 8) || h.size < 12 || h.size > remaining || h.size > f.MaxUnitBytes+68 {
		return head{}, false
	}
	switch h.kind {
	case marker, padding:
	case inode:
		if h.size < 68 {
			return head{}, false
		}
	case dirent:
		if h.size < 41 || h.size > 294 {
			return head{}, false
		}
	default:
		return head{}, false
	}
	return h, true
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no supported JFFS2 header at image origin"}
	if e := ctx.Err(); e != nil {
		return nil, p, e
	}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	if m.Size < 41 {
		return nil, p, nil
	}
	d := &disk{m: m, order: binary.LittleEndian}
	// Recognize the first inode or dirent, allowing leading clean markers.
	// A clean marker alone is not enough to identify a usable volume.
	var at int64
	for range 16 {
		if m.Size-at < 12 {
			return nil, p, nil
		}
		b, ok, e := f.Exact(ctx, m.View, at, 12)
		if e != nil || !ok {
			return nil, p, e
		}
		if at == 0 && binary.BigEndian.Uint16(b) == 0x1985 {
			d.order = binary.BigEndian
		}
		h, ok := d.header(b, m.Size-at)
		if !ok {
			return nil, p, nil
		}
		if h.kind == inode || h.kind == dirent {
			d.id = fmt.Sprintf("jffs2-%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%x", v.ID(), v.Version(), m.Size, b))))
			p = f.Probe{Matched: true, VolumeID: d.id, BlockSize: 4, Reason: "JFFS2 aligned main area, bounded node and header CRC, " + d.order.String()}
			if m.Size > maxSize {
				p.Unsupported = "image exceeds bounded JFFS2 scan"
			}
			return d, p, nil
		}
		at += (h.size + 3) &^ 3
	}
	return nil, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}

// Skip only known erased words. Never search through unknown bytes, which
// could contain a rename, unlink, truncation or a newer inode revision.
func (d *disk) erased(ctx context.Context, at int64) (int64, error) {
	b, ok, e := f.Exact(ctx, d.m.View, at, min(64<<10, d.m.Size-at))
	if e != nil {
		return at, e
	}
	if !ok {
		// A gap might be inside a later payload. Narrow the read until the
		// next header is found or a genuinely unknown word is encountered.
		for n := min(int64(32<<10), d.m.Size-at); n >= 4; n = (n / 2) &^ 3 {
			b, ok, e = f.Exact(ctx, d.m.View, at, n)
			if e != nil {
				return at, e
			}
			if ok {
				break
			}
		}
		if !ok {
			return at, f.ErrGap
		}
	}
	i := 0
	for i < len(b) && b[i] == 0xff {
		i++
	}
	if int64(i) == d.m.Size-at {
		return d.m.Size, nil
	}
	if i < 4 {
		return at, f.ErrCorrupt
	}
	return at + int64(i&^3), nil
}

func (d *disk) scan(ctx context.Context) (int64, error) {
	d.files = make(map[uint32]*file)
	var at int64
	total := 0
	for at < d.m.Size {
		if e := ctx.Err(); e != nil {
			return at, e
		}
		n := min(int64(12), d.m.Size-at)
		b, ok, e := f.Exact(ctx, d.m.View, at, n)
		if e != nil {
			return at, e
		}
		if !ok {
			return at, f.ErrGap
		}
		if b[0] == 0xff {
			at, e = d.erased(ctx, at)
			if e != nil {
				return at, e
			}
			continue
		}
		h, ok := d.header(b, d.m.Size-at)
		if !ok {
			return at, f.ErrCorrupt
		}
		total++
		if total > maxNodes {
			return at, f.ErrBudget
		}
		if !h.obsolete {
			switch h.kind {
			case dirent, inode:
				count := h.size
				if h.kind == inode {
					count = 68
				}
				head, ok, e := f.Exact(ctx, d.m.View, at, count)
				if e != nil {
					return at, e
				}
				if !ok {
					return at, f.ErrGap
				}
				if h.kind == dirent {
					e = d.addEntry(at, head)
				} else {
					e = d.addInode(ctx, at, h.size, head)
				}
				if e != nil {
					return at, e
				}
			}
		}
		at += (h.size + 3) &^ 3
	}
	return at, nil
}

type scanner struct {
	files []f.Object
	notes []f.Finding
}

func (s *scanner) note(why string) {
	if len(s.notes) < 128 {
		s.notes = append(s.notes, f.Finding{Check: "JFFS2 nodes", Result: "unavailable", Reason: why})
	}
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, check, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || check != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	s := &scanner{}
	at, e := d.scan(ctx)
	if e == f.ErrGap || e == f.ErrCorrupt {
		s.note(fmt.Sprintf("byte %d, missing, inconsistent or unsupported metadata, cannot exclude newer entries", at))
		return s, nil
	}
	if e != nil {
		return nil, e
	}
	if e = d.build(ctx, s); e != nil {
		return nil, e
	}
	return s, nil
}
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if limit < 1 || cursor > uint64(len(s.files)) {
		return f.Batch{}, f.ErrRange
	}
	b := f.Batch{}
	if cursor == 0 {
		b.Issues = slices.Clone(s.notes)
	}
	i := int(cursor)
	cost := 0
	for i < len(s.files) && len(b.Objects) < min(64, limit) && cost < 4096 {
		obj := s.files[i]
		b.Objects = append(b.Objects, obj)
		cost += len(obj.Runs) + len(obj.Links)
		i++
	}
	b.Next = uint64(i)
	b.Done = i == len(s.files)
	return b, nil
}
