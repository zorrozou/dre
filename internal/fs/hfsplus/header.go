// Package hfsplus enumerates verified, clean HFS+ and HFSX file forks.
package hfsplus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"

	"github.com/zorrozou/dre/pkg/btree"
	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type Driver struct{}

func (Driver) Spec() f.Spec         { return f.Spec{Name: "hfsplus", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true} }

var be = binary.BigEndian

func u16(b []byte, i int) uint16 { return be.Uint16(b[i:]) }
func u32(b []byte, i int) uint32 { return be.Uint32(b[i:]) }
func u64(b []byte, i int) uint64 { return be.Uint64(b[i:]) }
func number(x uint32) string     { return strconv.FormatUint(uint64(x), 10) }

type disk struct {
	vol          f.Volume
	m            f.Member
	id           string
	header       []byte
	block, total int64
	allocation   *cluster.Table
	claims       []claim
	cat          f.View
	extra        map[forkID][]extentRecord
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	var p f.Probe
	if err := ctx.Err(); err != nil {
		return nil, p, err
	}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	h, ok, e := f.Exact(ctx, m.View, 1024, 512)
	if e != nil {
		return nil, p, e
	}
	if !ok || string(h[:2]) != "H+" && string(h[:2]) != "HX" {
		p.Reason = "no complete HFS+ volume header"
		return nil, p, nil
	}
	p.Matched = true
	p.VolumeID = fmt.Sprintf("%04x-%016x-%08x", u16(h, 0), u64(h, 104), u32(h, 16))
	p.Reason = "HFS+ primary volume header"
	bad := func(why string) (*disk, f.Probe, error) { p.Unsupported = why; return nil, p, nil }
	if u32(h, 0) != 0x482b0004 && u32(h, 0) != 0x48580005 {
		return bad("unrecognized HFS+ or HFSX version")
	}
	flags := u32(h, 4)
	if flags&0x100 == 0 || flags&0x2800 != 0 || u32(h, 12) != 0 {
		return bad("requires clean non-journaled HFS+ volume")
	}
	block, total := int64(u32(h, 40)), int64(u32(h, 44))
	if block < 512 || block > 1<<20 || block&(block-1) != 0 || total < 8 || total > m.Size/block || u32(h, 48) > u32(h, 44) {
		return bad("invalid allocation block geometry")
	}
	p.BlockSize = block
	// Alternate headers can predate clean unmounts. Only compare stable
	// geometry and identity. Never borrow mutable roots or counters from it.
	alternate, ok, e := f.Exact(ctx, m.View, total*block-1024, 512)
	if e != nil {
		return nil, p, e
	}
	if !ok || !bytes.Equal(h[:4], alternate[:4]) || !bytes.Equal(h[40:48], alternate[40:48]) || !bytes.Equal(h[104:112], alternate[104:112]) {
		return bad("alternate header geometry or volume identity unavailable or inconsistent")
	}
	d := &disk{vol: v, m: m, id: p.VolumeID, header: h, block: block, total: total, extra: map[forkID][]extentRecord{}}
	return d, p, nil
}

func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}

func prepare(ctx context.Context, v f.Volume, p f.Probe) (*disk, error) {
	d, again, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || again != p {
		return nil, f.ErrCorrupt
	}
	if e = d.system(ctx); e != nil {
		return nil, e
	}
	return d, nil
}

func damage(err error) bool {
	return errors.Is(err, f.ErrGap) || errors.Is(err, f.ErrCorrupt) || errors.Is(err, btree.ErrInvalid)
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, err := prepare(ctx, v, p)
	if err != nil {
		return nil, err
	}
	return d.catalog(ctx)
}

func (Driver) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, err := v.Single()
	if err != nil || m.ID != q.Member {
		return f.ErrRange
	}
	d, err := prepare(ctx, v, p)
	if err != nil {
		if damage(err) {
			return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: "HFS+ system file unavailable"})
		}
		return err
	}
	return q.Units(ctx, f.Span{Length: d.block * d.total}, d.block, "HFS+ allocation file", func(i int64) (u.Kind, error) {
		bit, e := d.allocation.At(ctx, uint64(i))
		if e != nil {
			if damage(e) {
				return u.Unknown, nil
			}
			return "", e
		}
		if bit == 1 {
			return u.Used, nil
		}
		return u.Free, nil
	}, emit)
}
