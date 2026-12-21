// Package pairfs demonstrates a volume with an independently located second
// data device. This teaching format is never registered in the production CLI.
package pairfs

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct{}

var _ f.MultiDevice = Driver{}

func (Driver) Spec() f.Spec { return f.Spec{Name: "pairfs", Version: "1"} }

// Slot information comes from the declaration, before any data is read.
// A missing auxiliary slot can still leave a useful primary fragment.
func (Driver) ValidateMembers(slots []f.Slot) error {
	if len(slots) != 2 {
		return f.ErrRange
	}
	seen := map[string]bool{}
	for _, m := range slots {
		if seen[m.ID] || m.Size <= 16 {
			return f.ErrRange
		}
		seen[m.ID] = true
		if !(m.ID == "data" && m.Role == "data" && !m.Missing || m.ID == "second" && m.Role == "payload") {
			return f.ErrRange
		}
	}
	return nil
}

// Each 16-byte header contains a role magic, a 64-bit volume ID and a 32-bit
// generation. Never combine a readable but stale or foreign second member.
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	var p f.Probe
	left, l := v.Member("data")
	right, r := v.Member("second")
	if !l || !r || len(v.Members()) != 2 || left.View == nil || left.Role != "data" || right.Role != "payload" || left.Size <= 16 || right.Size <= 16 || left.Size > math.MaxInt64-right.Size {
		return p, f.ErrRange
	}
	head, ok, e := f.Exact(ctx, left.View, 0, 16)
	if e != nil {
		return p, e
	}
	if !ok || string(head[:4]) != "PR-0" {
		return f.Probe{Reason: "primary header unavailable"}, nil
	}
	id := binary.LittleEndian.Uint64(head[4:12])
	gen := binary.LittleEndian.Uint32(head[12:16])
	if id == 0 || gen == 0 {
		return p, f.ErrCorrupt
	}
	p = f.Probe{Matched: true, VolumeID: fmt.Sprintf("%016x", id), Reason: "primary header, second member absent"}
	if right.View != nil {
		other, ok, e := f.Exact(ctx, right.View, 0, 16)
		if e != nil {
			return f.Probe{}, e
		}
		if !ok || string(other[:4]) != "PR-1" || string(other[4:]) != string(head[4:]) {
			p.Unsupported = "second member identity or generation mismatch"
			return p, nil
		}
		p.Reason = "member identities and generations agree"
	}
	return p, nil
}

func (d Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	actual, e := d.Probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !actual.Matched || actual.Unsupported != "" || actual != p {
		return nil, f.ErrCorrupt
	}
	left, _ := v.Member("data")
	right, _ := v.Member("second")
	raw, ok, e := f.Exact(ctx, left.View, 12, 4)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	gen := fmt.Sprint(binary.LittleEndian.Uint32(raw))
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if e := ctx.Err(); e != nil {
			return f.Batch{}, e
		}
		if cursor > 1 || limit < 1 {
			return f.Batch{}, f.ErrRange
		}
		b := f.Batch{Done: true, Next: 1}
		if cursor == 1 {
			return b, nil
		}
		a, z := left.Size-16, right.Size-16
		b.Objects = []f.Object{{
			Key: f.Key{Volume: p.VolumeID, Generation: gen, Object: "1"}, Status: f.Deleted, Size: a + z,
			Evidence: []f.Finding{{Check: "member set", Result: "observed", Reason: p.Reason}},
			Runs: []f.Run{
				{Span: f.Span{Length: a}, State: f.Data, Member: left.ID, Physical: 16},
				{Span: f.Span{Offset: a, Length: z}, State: f.Data, Member: right.ID, Physical: 16},
			},
		}}
		return b, nil
	}), nil
}
