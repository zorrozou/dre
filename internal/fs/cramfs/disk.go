// Package cramfs reads regular files from bounded FSID-v2 CramFS images.
// It never follows a symlink or opens devices named by the image.
package cramfs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

const (
	magic     = 0x28cd3d45
	superSize = 76
	v2        = 1
	sorted    = 2
	holes     = 0x100
	shifted   = 0x400
	extended  = 0x800
	maxFiles  = 65536
	maxPages  = 262144
)

type Driver struct{}

func (Driver) Spec() f.Spec         { return f.Spec{Name: "cramfs", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true, Codecs: []string{"zlib"}} }

type disk struct {
	m                         f.Member
	order                     binary.ByteOrder
	at, size                  int64
	flags, files, blocks, crc uint32
	root                      inode
	id                        string
	claims                    []u.Claim
}

func (d *disk) exact(ctx context.Context, off, n int64) ([]byte, error) {
	if !(f.Span{Length: d.size}).Contains(f.Span{Offset: off, Length: n}) {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.m.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

func header(m f.Member, at int64, b []byte) (*disk, f.Probe) {
	p := f.Probe{Reason: "no validated CramFS superblock"}
	if len(b) != superSize || string(b[16:32]) != "Compressed ROMFS" {
		return nil, p
	}
	d := &disk{m: m, at: at}
	switch {
	case binary.LittleEndian.Uint32(b) == magic:
		d.order = binary.LittleEndian
	case binary.BigEndian.Uint32(b) == magic:
		d.order = binary.BigEndian
	default:
		return nil, p
	}
	read := d.order.Uint32
	d.size = int64(read(b[4:]))
	d.flags = read(b[8:])
	d.crc = read(b[32:])
	d.blocks, d.files = read(b[40:]), read(b[44:])
	d.root = d.unpack(b[64:], at+64)
	r := d.root
	if d.size < at+superSize || d.size > m.Size || d.size%4 != 0 || read(b[12:]) != 0 ||
		r.kind != folder || r.width != 0 || r.size%4 != 0 || r.start < at+superSize || r.start > d.size-r.size ||
		d.flags&shifted == 0 && r.start != at+superSize {
		return nil, p
	}
	unsupported := ""
	switch {
	case d.flags&v2 == 0 || d.flags & ^uint32(v2|sorted|holes|shifted|extended) != 0:
		unsupported = "requires FSID v2 and known CramFS flags"
	case d.files == 0:
		return nil, p
	case d.files > maxFiles || d.blocks > maxPages || d.size > 288<<20:
		unsupported = "CramFS planning limits exceeded"
	}
	d.id = fmt.Sprintf("cramfs-%d-%x", at, sha256.Sum256(b))
	return d, f.Probe{Matched: true, VolumeID: d.id, Reason: fmt.Sprintf("CramFS %v header at %d, bounded root at %d, verify page count on open", d.order, at, r.start), Unsupported: unsupported}
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no validated CramFS superblock"}
	if e := ctx.Err(); e != nil {
		return nil, p, e
	}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	var found *disk
	for _, at := range []int64{0, 512} {
		if m.Size < at+superSize {
			continue
		}
		b, ok, err := f.Exact(ctx, m.View, at, superSize)
		if err != nil {
			return nil, p, err
		}
		if !ok {
			continue
		}
		d, now := header(m, at, b)
		if d == nil {
			continue
		}
		if found != nil {
			p.Unsupported = "two plausible CramFS headers at 0 and 512"
			return found, p, nil
		}
		found, p = d, now
	}
	return found, p, nil
}

func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}

// FSID v2 covers the image including final padding but excludes the
// optional boot prefix. Compute the checksum with the CRC field zeroed
// without modifying the source, even on the opposite byte order.
func (d *disk) verify(ctx context.Context) error {
	left := f.Span{Offset: d.at, Length: 32}
	right := f.Span{Offset: d.at + 36, Length: d.size - d.at - 36}
	ix, e := f.IndexCRC32(ctx, d.m.View, crc32.IEEE, []f.Span{left, right}, nil)
	if e != nil {
		return e
	}
	value, e := ix.Sum(left, 0)
	if e != nil {
		return e
	}
	value, e = ix.Sum(right, crc32.Update(value, crc32.IEEETable, []byte{0, 0, 0, 0}))
	if e != nil {
		return e
	}
	if value != d.crc {
		return f.ErrCorrupt
	}
	return nil
}

type scanner struct {
	files []f.Object
	notes []f.Finding
}

func (s *scanner) note(why string) {
	s.notes = append(s.notes, f.Finding{Check: "CramFS image", Result: "unavailable", Reason: why})
}

func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, now, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || now != p || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	s := &scanner{}
	integrity := "matched"
	switch e = d.verify(ctx); e {
	case nil:
	case f.ErrGap:
		integrity = "unavailable"
		s.note("image CRC cannot be verified across a gap; mapped names have structural evidence only")
	case f.ErrCorrupt:
		s.note("FSID v2 image CRC mismatch; directory and data changes cannot be distinguished")
		return s, nil
	default:
		return nil, e
	}
	e = d.scan(ctx, s, integrity)
	if e == f.ErrCorrupt || e == f.ErrGap {
		s.files = nil
		s.note("incomplete or inconsistent directories, page count, pointer tables or physical ownership")
		return s, nil
	}
	return s, e
}

func (s *scanner) Next(ctx context.Context, cur uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if cur > uint64(len(s.files)) || limit < 1 {
		return f.Batch{}, f.ErrRange
	}
	var b f.Batch
	if cur == 0 {
		b.Issues = slices.Clone(s.notes)
	}
	i, cost := int(cur), 0
	for i < len(s.files) && len(b.Objects) < min(limit, 64) && cost < 4096 {
		o := s.files[i]
		cost += 1 + len(o.Runs)
		b.Objects = append(b.Objects, o)
		i++
	}
	b.Next = uint64(i)
	b.Done = i == len(s.files)
	return b, nil
}
