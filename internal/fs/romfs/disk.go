// Package romfs reads reachable regular files from bounded Linux -rom1fs-
// images. File contents have no independent ROMFS checksum.
package romfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	magic      = "-rom1fs-"
	link       = 0
	directory  = 1
	regular    = 2
	symlink    = 3
	maxEntries = 65536
)

type Driver struct{}

func (Driver) Spec() f.Spec            { return f.Spec{Name: "romfs", Version: "1"} }
func (Driver) Features() f.Features    { return f.Features{Live: true} }
func (Driver) Anchor() ([]byte, int64) { return []byte(magic), 0 }
func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	d, p, e := probe(ctx, v)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return 0, e
	}
	return d.size, nil
}

type disk struct {
	member     f.Member
	size, root int64
	id         string
}
type record struct {
	at, next, target, size, data, end int64
	name                              string
	kind                              uint32
}

func aligned(n int64) int64 { return (n + 15) &^ 15 }

func sum(b []byte) uint32 {
	var s uint32
	for len(b) >= 4 {
		s += binary.BigEndian.Uint32(b)
		b = b[4:]
	}
	return s
}

func (d disk) exact(ctx context.Context, off, n int64) ([]byte, error) {
	if off < 0 || n <= 0 || off > d.size-n {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.member.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

func (d disk) valid(at int64) bool {
	return at >= d.root && at%16 == 0 && at <= d.size-32
}

// Read only the padded header. A gap just after its terminator belongs
// to data, not to the name or its metadata checksum.
func (d disk) read(ctx context.Context, at int64) (record, error) {
	if !d.valid(at) {
		return record{}, f.ErrCorrupt
	}
	h, e := d.exact(ctx, at, 32)
	if e != nil {
		return record{}, e
	}
	be := binary.BigEndian.Uint32
	word := be(h)
	r := record{at: at, next: int64(word &^ 15), kind: word & 7, target: int64(be(h[4:])), size: int64(be(h[8:]))}
	if r.next != 0 && !d.valid(r.next) {
		return record{}, f.ErrCorrupt
	}
	// Up to 127 name bytes and one NUL. The name padding is part of
	// this checksum. Never infer structure from a byte in file data.
	var raw [128]byte
	copy(raw[:16], h[16:])
	s := sum(h)
	for n := 16; ; n += 16 {
		if e = ctx.Err(); e != nil {
			return record{}, e
		}
		if n > len(raw) {
			return record{}, f.ErrCorrupt
		}
		if n > 16 {
			chunk, err := d.exact(ctx, at+int64(n), 16)
			if err != nil {
				return record{}, err
			}
			copy(raw[n-16:n], chunk)
			s += sum(chunk)
		}
		k := bytes.IndexByte(raw[n-16:n], 0)
		if k < 0 {
			continue
		}
		end := k + n - 16
		if end == 0 || s != 0 || bytes.Contains(raw[:end], []byte{'/'}) || !zero(raw[end:n]) {
			return record{}, f.ErrCorrupt
		}
		r.name = string(raw[:end])
		r.data = at + 16 + int64(n)
		break
	}
	r.end = r.data + aligned(r.size)
	if r.end > d.size || r.kind != regular && r.kind != symlink && r.size != 0 {
		return record{}, f.ErrCorrupt
	}
	switch r.kind {
	case link, directory:
		if !d.valid(r.target) {
			return record{}, f.ErrCorrupt
		}
	case 4, 5: // device numbers, never dereferenced
	default:
		if r.target != 0 {
			return record{}, f.ErrCorrupt
		}
	}
	return r, nil
}
func zero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
func broken(e error) bool { return errors.Is(e, f.ErrCorrupt) || errors.Is(e, f.ErrGap) }

func probe(ctx context.Context, v f.Volume) (disk, f.Probe, error) {
	no := f.Probe{Reason: "no validated Linux ROMFS root and prefix"}
	if e := ctx.Err(); e != nil {
		return disk{}, no, e
	}
	m, e := v.Single()
	if e != nil {
		return disk{}, no, e
	}
	if m.Size < 96 {
		return disk{}, no, nil
	}
	h, ok, e := f.Exact(ctx, m.View, 0, 16)
	if e != nil || !ok || string(h[:8]) != magic {
		return disk{}, no, e
	}
	d := disk{member: m, size: int64(binary.BigEndian.Uint32(h[8:]))}
	if d.size < 96 || d.size > m.Size || d.size%16 != 0 {
		return disk{}, no, nil
	}
	b, e := d.exact(ctx, 0, min(d.size, 512))
	if broken(e) {
		return disk{}, no, nil
	}
	if e != nil {
		return disk{}, no, e
	}
	if !bytes.Equal(b[:16], h) || sum(b) != 0 {
		return disk{}, no, nil
	}
	n := bytes.IndexByte(b[16:min(144, len(b))], 0)
	if n < 0 {
		return disk{}, no, nil
	}
	d.root = aligned(16 + int64(n) + 1)
	if d.root > d.size-64 || !zero(b[16+n:d.root]) {
		return disk{}, no, nil
	}
	root, e := d.read(ctx, d.root)
	if e != nil && !broken(e) {
		return disk{}, no, e
	}
	if e != nil || root.kind != directory || root.target != d.root || root.name != "." || root.next == 0 {
		return disk{}, no, nil
	}
	d.id = fmt.Sprintf("romfs-%x", sha256.Sum256(b))
	return d, f.Probe{Matched: true, VolumeID: d.id, BlockSize: 16, Reason: fmt.Sprintf("Linux ROMFS, checked first %d bytes and root at %d, logical size %d", len(b), d.root, d.size)}, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, actual, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !p.Matched || p != actual {
		return nil, f.ErrCorrupt
	}
	objects, e := d.scan(ctx)
	if broken(e) {
		return f.ObjectList{Issues: []f.Finding{{Check: "ROMFS directory", Result: "unavailable", Reason: "missing or inconsistent header, checksum, allocation or directory link"}}}, nil
	}
	if e != nil {
		return nil, e
	}
	return f.ObjectList{Objects: objects}, nil
}
