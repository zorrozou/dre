// Package udf reads a closed, single physical partition with ECMA-167
// descriptors. Partition reference numbers are never physical addresses.
package udf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type Driver struct{}

func (Driver) Spec() f.Spec         { return f.Spec{Name: "udf", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true} }

var le = binary.LittleEndian
var unsupported = errors.New("unsupported UDF structure")

func h(b []byte, o int) uint16 { return le.Uint16(b[o:]) }
func w(b []byte, o int) uint32 { return le.Uint32(b[o:]) }
func q(b []byte, o int) uint64 { return le.Uint64(b[o:]) }
func zero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// Validate the whole claimed descriptor body before exposing fields.
// Each caller also requires that its parsed fields are covered by this CRC.
func tag(b []byte, at int64, version uint16) ([]byte, error) {
	if len(b) < 16 || at < 0 || at > math.MaxUint32 || int64(w(b, 12)) != at || h(b, 2) != version || b[5] != 0 {
		return nil, f.ErrCorrupt
	}
	var c byte
	for i, x := range b[:16] {
		if i != 4 {
			c += x
		}
	}
	end := 16 + int(h(b, 10))
	if c != b[4] || end == 16 || end > len(b) || f.CRC16ITU(0, b[16:end]) != h(b, 8) {
		return nil, f.ErrCorrupt
	}
	return b[:end], nil
}

func exact(ctx context.Context, m f.Member, at, length int64) ([]byte, error) {
	if !(f.Span{Length: m.Size}).Contains(f.Span{Offset: at, Length: length}) {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, m.View, at, length)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

func isolated(e error) bool { return e == f.ErrCorrupt || e == f.ErrGap }

func recognition(ctx context.Context, m f.Member, step int64) (uint16, error) {
	var state int
	var ver uint16
	for i := int64(0); i < 32; i++ {
		b, e := exact(ctx, m, 32768+i*step, 7)
		if e != nil {
			return 0, e
		}
		switch string(b[1:6]) {
		case "CD001":
			if state != 0 {
				return 0, f.ErrCorrupt
			}
			continue
		case "BEA01":
			if state != 0 {
				return 0, f.ErrCorrupt
			}
			state = 1
		case "NSR02", "NSR03":
			if state != 1 {
				return 0, f.ErrCorrupt
			}
			state = 2
			ver = uint16(b[5] - '0')
		case "TEA01":
			if state != 2 || b[0] != 0 || b[6] != 1 {
				return 0, f.ErrCorrupt
			}
			return ver, nil
		default:
			return 0, f.ErrCorrupt
		}
		if b[0] != 0 || b[6] != 1 {
			return 0, f.ErrCorrupt
		}
	}
	return 0, f.ErrCorrupt
}

type extent struct{ start, count int64 }

func (e extent) end() int64 { return e.start + e.count }
func (e extent) valid(bound int64) bool {
	return e.count > 0 && e.start >= 0 && e.start <= bound-e.count
}
func (e extent) overlaps(r extent) bool { return e.start < r.end() && r.start < e.end() }

type volumeSet struct{ primary, part, logical []byte }
type disk struct {
	m                   f.Member
	block, total        int64
	version, revision   uint16
	main, reserve, part extent
	bitmap              extent
	free                int64
	anchors             []int64
	proof, id           string
	root                uint32
	claims              []u.Claim
}

func (d *disk) volumeExtent(b []byte) extent {
	length := int64(w(b, 0))
	if length%d.block != 0 || length/d.block > 256 {
		return extent{}
	}
	return extent{int64(w(b, 4)), length / d.block}
}
func (d *disk) read(ctx context.Context, at int64) ([]byte, error) {
	if at < 0 || at >= d.total {
		return nil, f.ErrCorrupt
	}
	b, e := exact(ctx, d.m, at*d.block, d.block)
	if e != nil {
		return nil, e
	}
	return tag(b, at, d.version)
}

func (d *disk) locate(ctx context.Context) error {
	var ref []byte
	for _, at := range []int64{256, d.total - 257, d.total - 1} {
		if at < 0 || at >= d.total || slices.Contains(d.anchors, at) {
			continue
		}
		b, e := d.read(ctx, at)
		if e != nil && !isolated(e) {
			return e
		}
		if e != nil || h(b, 0) != 2 || len(b) != 512 {
			continue
		}
		if ref != nil && !bytes.Equal(ref, b[16:32]) {
			return unsupported
		}
		ref = b[16:32]
		d.anchors = append(d.anchors, at)
	}
	if len(ref) == 0 {
		return f.ErrCorrupt
	}
	d.main = d.volumeExtent(ref)
	d.reserve = d.volumeExtent(ref[8:])
	if !d.main.valid(d.total) || !d.reserve.valid(d.total) || d.main.overlaps(d.reserve) {
		return unsupported
	}
	return nil
}

func (d *disk) sequence(ctx context.Context, x extent) (volumeSet, error) {
	var v volumeSet
	for at := x.start; at < x.end(); at++ {
		b, e := d.read(ctx, at)
		if e != nil {
			return v, e
		}
		switch h(b, 0) {
		case 1:
			if len(b) != 512 {
				return v, f.ErrCorrupt
			}
			if v.primary != nil {
				return v, unsupported
			}
			v.primary = b
		case 5:
			if len(b) != 512 {
				return v, f.ErrCorrupt
			}
			if v.part != nil {
				return v, unsupported
			}
			v.part = b
		case 6:
			if len(b) < 440 || int64(len(b)) != 440+int64(w(b, 264)) {
				return v, f.ErrCorrupt
			}
			if v.logical != nil {
				return v, unsupported
			}
			v.logical = b
		case 4, 7: // implementation use and unallocated space
		case 8:
			if v.primary == nil || v.part == nil || v.logical == nil {
				return v, f.ErrCorrupt
			}
			return v, nil
		default:
			return v, unsupported
		}
	}
	return v, f.ErrCorrupt
}

func regID(b []byte, label string) bool {
	return len(b) >= 32 && string(bytes.TrimRight(b[1:24], "\x00")) == label
}

func (d *disk) choose(ctx context.Context) (volumeSet, error) {
	main, em := d.sequence(ctx, d.main)
	if em != nil && !isolated(em) {
		return main, em
	}
	reserve, er := d.sequence(ctx, d.reserve)
	if er != nil && !isolated(er) {
		return main, er
	}
	switch {
	case em != nil && er != nil:
		return main, f.ErrCorrupt
	case em != nil:
		d.proof = "only reserve sequence validated"
		return reserve, nil
	case er != nil:
		d.proof = "only main sequence validated"
		return main, nil
	}
	if !bytes.Equal(main.part[16:], reserve.part[16:]) || !bytes.Equal(main.logical[16:], reserve.logical[16:]) {
		return main, unsupported
	}
	d.proof = "main and reserve descriptors agree"
	a, b := main.primary, reserve.primary
	if !bytes.Equal(a[16:], b[16:]) {
		// Some genisoimage bridged discs generate the two set IDs at
		// separate instants. This field is never used to combine volumes.
		if !regID(a[388:], "*genisoimage") || !bytes.Equal(a[16:72], b[16:72]) ||
			!bytes.Equal(a[200:], b[200:]) || a[72] != 8 || b[72] != 8 || a[199] != 17 || b[199] != 17 {
			return main, unsupported
		}
		d.proof = fmt.Sprintf("genisoimage primary set IDs differ (%x, %x), partition and logical descriptors agree", a[73:89], b[73:89])
	}
	return main, nil
}

func cs0(b []byte) bool {
	return len(b) >= 64 && b[0] == 0 && string(bytes.TrimRight(b[1:64], "\x00")) == "OSTA Compressed Unicode"
}
func (d *disk) layout(ctx context.Context, v volumeSet) error {
	a, p, l := v.primary, v.part, v.logical
	if h(a, 56) != 1 || h(a, 58) != 1 || h(p, 20) != 1 || !regID(p[24:], fmt.Sprintf("+NSR%02d", d.version)) ||
		!cs0(l[20:]) || int64(w(l, 212)) != d.block || !regID(l[216:], "*OSTA UDF Compliant") ||
		w(l, 268) != 1 || w(l, 264) != 6 || l[440] != 1 || l[441] != 6 || h(l, 442) != 1 || h(l, 444) != h(p, 22) {
		return unsupported
	}
	d.revision = h(l, 240)
	switch d.revision {
	case 0x0102, 0x0150, 0x0200, 0x0201:
	default:
		return unsupported
	}
	if (d.revision < 0x200) != (d.version == 2) {
		return unsupported
	}
	d.part = extent{int64(w(p, 188)), int64(w(p, 192))}
	integrity := d.volumeExtent(l[432:])
	occupied := []extent{d.part, d.main, d.reserve, integrity}
	for _, at := range d.anchors {
		occupied = append(occupied, extent{at, 1})
	}
	for i, x := range occupied {
		if !x.valid(d.total) || x.start*d.block < 32768 {
			return f.ErrCorrupt
		}
		for _, y := range occupied[:i] {
			if x.overlaps(y) {
				return f.ErrCorrupt
			}
		}
	}
	b, e := d.read(ctx, integrity.start)
	if e != nil {
		return e
	}
	if len(b) < 134 || h(b, 0) != 9 || w(b, 28) != 1 || !zero(b[32:40]) ||
		w(b, 72) != 1 || int64(w(b, 76))+88 != int64(len(b)) || int64(w(b, 84)) != d.part.count ||
		h(b, 128) > d.revision {
		return unsupported
	}
	d.free = int64(w(b, 80))
	if d.free > d.part.count || d.part.start <= 256 {
		return f.ErrCorrupt
	}
	if integrity.count > 1 {
		stop, err := d.read(ctx, integrity.start+1)
		if err != nil {
			return err
		}
		if h(stop, 0) != 8 || len(stop) != 512 {
			return unsupported
		}
	}
	// A physical map does not authorize interpreting a VAT or a sparing table.
	if !zero(p[56:64]) || !zero(p[72:96]) {
		return unsupported
	}
	if !zero(p[64:72]) {
		n := int64(w(p, 64))
		if n >= 1<<30 || n%d.block != 0 {
			return f.ErrCorrupt
		}
		d.bitmap = extent{int64(w(p, 68)), n / d.block}
		if e := d.claim(d.bitmap.start, n); e != nil {
			return e
		}
	}
	fs := l[248:264]
	if h(fs, 8) != 0 || w(fs, 0) == 0 || int64(w(fs, 0))%d.block != 0 || int64(w(fs, 0)) > 2*d.block {
		return unsupported
	}
	at := int64(w(fs, 4))
	if e := d.claim(at, int64(w(fs, 0))); e != nil {
		return e
	}
	b, e = d.descriptor(ctx, at)
	if e != nil {
		return e
	}
	if len(b) != 512 || h(b, 0) != 256 || !cs0(b[48:]) || !bytes.Equal(b[112:240], l[84:212]) || !cs0(b[240:]) ||
		!regID(b[416:], "*OSTA UDF Compliant") || h(b, 440) != d.revision || !zero(b[448:464]) {
		return f.ErrCorrupt
	}
	if int64(w(fs, 0)) == 2*d.block {
		stop, err := d.descriptor(ctx, at+1)
		if err != nil {
			return err
		}
		if h(stop, 0) != 8 || len(stop) != 512 {
			return unsupported
		}
	}
	if !zero(b[464:480]) {
		stream, e := d.reference(b[464:480])
		if e != nil {
			return e
		}
		if e = d.claim(int64(stream), d.block); e != nil {
			return e
		}
	}
	d.root, e = d.reference(b[400:416])
	if e != nil {
		return e
	}
	sum := sha256.New()
	for _, part := range [][]byte{a, p, l, b} {
		sum.Write(part)
	}
	d.id = fmt.Sprintf("udf-%x", sum.Sum(nil))
	return nil
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no consistent UDF volume recognition sequence and anchors"}
	if e := ctx.Err(); e != nil {
		return nil, p, e
	}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	var match *disk
	for _, stride := range []int64{2048, 4096} {
		ver, e := recognition(ctx, m, stride)
		if isolated(e) {
			continue
		}
		if e != nil {
			return nil, p, e
		}
		for _, size := range []int64{512, 1024, 2048, 4096} {
			if max(size, 2048) != stride || m.Size%size != 0 || m.Size/size < 257 || m.Size/size > 1<<32 {
				continue
			}
			d := &disk{m: m, version: ver, block: size, total: m.Size / size}
			e = d.locate(ctx)
			if isolated(e) {
				continue
			}
			if e != nil && e != unsupported {
				return nil, p, e
			}
			if match != nil || e == unsupported {
				p.Matched = true
				p.VolumeID = "udf-unresolved"
				p.Unsupported = "conflicting UDF anchors, multiple geometries or unsupported descriptor bounds"
				return nil, p, nil
			}
			match = d
		}
	}
	if match == nil {
		return nil, p, nil
	}
	d := match
	p = f.Probe{Matched: true, BlockSize: d.block, VolumeID: "udf-unresolved", Reason: fmt.Sprintf("NSR%02d, %d checked anchors", d.version, len(d.anchors))}
	list, e := d.choose(ctx)
	if e == nil {
		e = d.layout(ctx, list)
	}
	if e == unsupported || isolated(e) {
		p.Unsupported = "requires consistent sequences, one type-1 physical partition, closed integrity and a readable file set"
		return nil, p, nil
	}
	if e != nil {
		return nil, p, e
	}
	p.VolumeID = d.id
	p.Reason += fmt.Sprintf(", UDF %x, %s", d.revision, d.proof)
	return d, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
