package udf

import (
	"context"
	"fmt"
	"math"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (d *disk) claim(at, n int64) error {
	x := extent{at, (n + d.block - 1) / d.block}
	if !x.valid(d.part.count) {
		return f.ErrCorrupt
	}
	if len(d.claims) >= 262144 {
		return f.ErrBudget
	}
	d.claims = append(d.claims, u.Claim{Member: d.m.ID, Span: f.Span{Offset: (at + d.part.start) * d.block, Length: x.count * d.block}})
	return nil
}
func (d *disk) reference(b []byte) (uint32, error) {
	if len(b) != 16 || int64(w(b, 0)) != d.block || h(b, 8) != 0 || int64(w(b, 4)) >= d.part.count || h(b, 10) != 0 {
		return 0, f.ErrCorrupt
	}
	return w(b, 4), nil
}

func (d *disk) descriptor(ctx context.Context, at int64) ([]byte, error) {
	if at < 0 || at >= d.part.count {
		return nil, f.ErrCorrupt
	}
	b, e := exact(ctx, d.m, (d.part.start+at)*d.block, d.block)
	if e != nil {
		return nil, e
	}
	return tag(b, at, d.version)
}

const (
	directory = 4
	ordinary  = 5
	symbolic  = 12
)

type inode struct {
	at     uint32
	unique uint64
	kind   byte
	links  uint16
	size   int64
	mode   uint16
	runs   []f.Run
	refs   []f.Link
}

func (d *disk) inode(ctx context.Context, where uint32) (*inode, error) {
	at := int64(where)
	if e := d.claim(at, d.block); e != nil {
		return nil, e
	}
	b, e := d.descriptor(ctx, at)
	if e != nil {
		return nil, e
	}
	base := 176
	switch h(b, 0) {
	case 261:
	case 266:
		base = 216
	default:
		return nil, unsupported
	}
	if len(b) < base || h(b, 20) != 4 || h(b, 24) != 1 || h(b, 34)&0xf800 != 0 {
		return nil, unsupported
	}
	n := &inode{at: where, unique: q(b, base-16), kind: b[27], links: h(b, 48), size: int64(q(b, 56)), mode: h(b, 34) & 7}
	if n.links == 0 || n.size < 0 {
		return nil, f.ErrCorrupt
	}
	switch n.kind {
	case directory, ordinary, symbolic:
	default:
		return nil, unsupported
	}
	recorded := q(b, 64)
	if base == 216 {
		if q(b, 64) != uint64(n.size) || !zero(b[136:168]) {
			return nil, unsupported
		}
		recorded = q(b, 72)
	} else if !zero(b[112:128]) {
		return nil, unsupported
	}
	attrs, ads := int64(w(b, base-8)), int64(w(b, base-4))
	if attrs%4 != 0 || int64(base)+attrs+ads != int64(len(b)) {
		return nil, f.ErrCorrupt
	}
	start := int64(base) + attrs
	if n.mode == 3 {
		if ads != n.size || recorded != 0 {
			return nil, f.ErrCorrupt
		}
		if n.size != 0 {
			n.runs = []f.Run{{Span: f.Span{Length: n.size}, State: f.Data, Member: d.m.ID, Physical: (d.part.start+at)*d.block + start, Reason: "UDF payload inside checked file entry"}}
		}
		return n, nil
	}
	step := 8
	if n.mode == 1 {
		step = 16
	} else if n.mode != 0 {
		return nil, unsupported
	}
	if e = d.allocations(n, b[start:], step, recorded); e != nil {
		return nil, e
	}
	return n, nil
}

func (d *disk) allocations(n *inode, b []byte, step int, recorded uint64) error {
	if len(b)%step != 0 {
		return f.ErrCorrupt
	}
	var cursor, blocks int64
	for i := 0; i < len(b); i += step {
		typ := w(b, i) >> 30
		length := int64(w(b, i) & 0x3fffffff)
		at := int64(w(b, i+4))
		if typ == 3 {
			return unsupported
		}
		if length <= 0 || cursor > math.MaxInt64-length || cursor+length > n.size || cursor%d.block != 0 ||
			step == 16 && (h(b, i+8) != 0 || !zero(b[i+10:i+16])) {
			return f.ErrCorrupt
		}
		r := f.Run{Span: f.Span{Offset: cursor, Length: length}}
		if typ != 2 {
			if e := d.claim(at, length); e != nil {
				return e
			}
		}
		switch typ {
		case 0:
			r.State, r.Member, r.Physical = f.Data, d.m.ID, (d.part.start+at)*d.block
			blocks += (length + d.block - 1) / d.block
		case 1, 2:
			if n.kind != ordinary || typ == 2 && at != 0 {
				return f.ErrCorrupt
			}
			r.State = f.Zero
			r.Reason = "UDF extent explicitly unrecorded"
		}
		cursor += length
		n.runs = append(n.runs, r)
	}
	if cursor != n.size || uint64(blocks) != recorded {
		return f.ErrCorrupt
	}
	return nil
}

func id(at uint32) string { return strconv.FormatUint(uint64(at), 10) }
func (d *disk) object(n *inode) f.Object {
	return f.Object{Key: f.Key{Volume: d.id, Tree: "physical", Object: id(n.at), Generation: strconv.FormatUint(n.unique, 10)}, Links: n.refs, Size: n.size, Runs: n.runs, Status: f.Live,
		Evidence: []f.Finding{
			{Check: "UDF physical partition", Result: "mapped", Reason: fmt.Sprintf("%d anchors, logical block %d, partition starts at %d, %s", len(d.anchors), d.block, d.part.start, d.proof)},
			{Check: "UDF file entry", Result: "checked", Reason: fmt.Sprintf("partition block %d, allocation mode %d, tag location, header sum and descriptor CRC16, no independent external payload checksum", n.at, n.mode)},
		}}
}
