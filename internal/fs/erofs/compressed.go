package erofs

import (
	"context"
	"math"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// A head names a start within its logical block. Continuations add no
// data reference. An end marker in the last block is not a data head.
type zentry struct {
	kind          uint16
	offset        uint16
	block         uint32
	back, forward uint16
	count         uint16 // first continuation may carry the stored block count
}

const (
	plainHead    = 0
	lzHead       = 1
	continuation = 2
)

func readFull(raw []byte, entries []zentry, big bool) error {
	if len(raw) != 8*len(entries) {
		return f.ErrCorrupt
	}
	for i := range entries {
		b := raw[i*8:]
		x := zentry{kind: u16(b), offset: u16(b[2:])}
		switch x.kind {
		case plainHead, lzHead:
			x.block = u32(b[4:])
		case continuation:
			if x.offset >= 4096 {
				return f.ErrCorrupt
			}
			x.back = u16(b[4:])
			x.forward = u16(b[6:])
			if big && x.back&2048 != 0 {
				x.count = x.back &^ 2048
				if x.count == 0 || x.count > 256 {
					return f.ErrCorrupt
				}
				x.back = 1
			}
			if x.back == 0 || x.forward == 0 || x.back >= 2048 {
				return f.ErrCorrupt
			}
		default:
			return f.ErrCorrupt
		}
		entries[i] = x
	}
	return nil
}

// In the original layout, the final pointer precedes the first block
// in the pack. The large-cluster layout starts on a block boundary.
// A count in slot zero describes a head in the preceding pack.
func unpackGroup(raw []byte, out []zentry, big bool) error {
	if (len(raw) != 8 && len(raw) != 32) || len(out) == 0 {
		return f.ErrCorrupt
	}
	capacity, width := 2, 16
	if len(raw) == 32 {
		capacity, width = 16, 14
	}
	if len(out) > capacity {
		return f.ErrCorrupt
	}
	next := uint64(u32(raw[len(raw)-4:]))
	if !big {
		next++
	}
	bits := raw[:len(raw)-4]
	for i := range out {
		n, e := cluster.ExtractBits(bits, uint64(i*width), width, cluster.LSB0)
		if e != nil {
			return e
		}
		x := zentry{kind: uint16(n >> 12)}
		low := uint16(n & 4095)
		switch x.kind {
		case plainHead, lzHead:
			if next > math.MaxUint32 {
				return f.ErrCorrupt
			}
			x.block = uint32(next)
			next++
			x.offset = low
		case continuation:
			if big && low&2048 != 0 {
				x.count = low &^ 2048
				if x.count == 0 || x.count > 256 || i > 0 && out[i-1].kind != lzHead {
					return f.ErrCorrupt
				}
				x.back = 1
				next += uint64(x.count)
				if i > 0 {
					next--
				}
			} else if low == 0 || low >= 2048 {
				return f.ErrCorrupt
			} else if i+1 == capacity {
				x.forward = low
			} else {
				x.back = low
			}
		default:
			return f.ErrCorrupt
		}
		out[i] = x
	}
	return nil
}
func (d *disk) index(ctx context.Context, n *inode, at int64, entries []zentry, packed, big bool) error {
	count := int64(len(entries))
	if n.layout == 1 {
		// Full format has eight reserved bytes after its map header.
		raw, e := d.exact(ctx, at, 8+count*8)
		if e != nil {
			return e
		}
		if !allZero(raw[:8]) {
			return f.ErrCorrupt
		}
		n.end = at + int64(len(raw))
		return readFull(raw[8:], entries, big)
	}
	initial := min(count, ((32-at%32)/4)&7)
	middle := int64(0)
	if packed {
		middle = (count - initial) / 16 * 16
	}
	length := round(initial*4, 8) + middle*2 + round((count-initial-middle)*4, 8)
	raw, e := d.exact(ctx, at, length)
	if e != nil {
		return e
	}
	n.end = at + length
	for i := int64(0); i < count; {
		if e := ctx.Err(); e != nil {
			return e
		}
		items, bytes := int64(2), 8
		if i >= initial && i < initial+middle {
			items = 16
			bytes = 32
		}
		if bytes > len(raw) {
			return f.ErrCorrupt
		}
		if e = unpackGroup(raw[:bytes], entries[i:min(i+items, count)], big); e != nil {
			return e
		}
		i += items
		raw = raw[bytes:]
	}
	if len(raw) != 0 {
		return f.ErrCorrupt
	}
	return nil
}

func storedBlocks(entries []zentry, i int) uint32 {
	if i+1 < len(entries) && entries[i+1].kind == continuation && entries[i+1].count > 0 {
		return uint32(entries[i+1].count)
	}
	return 1
}

// validateHeads checks all references in both directions. It only
// accepts contiguous physical blocks and no partial/shared compression.
func validateHeads(entries []zentry, size, unit int64, blocks uint32, compact, big bool) ([]int, error) {
	if size <= 0 || unit != 4096 || int64(len(entries)) != (size-1)/unit+1 || len(entries) == 0 || entries[0].kind == continuation || entries[0].offset != 0 {
		return nil, f.ErrCorrupt
	}
	heads := make([]int, 0, min(32768, len(entries)))
	last := -1
	var first uint32
	var total uint64
	for i, x := range entries {
		if x.kind == continuation {
			if last < 0 || !compact && x.offset != 0 && x.offset != entries[last].offset || x.back == 0 && x.forward == 0 || x.back > 0 && i-last != int(x.back) {
				return nil, f.ErrCorrupt
			}
			if x.count > 0 {
				if !big || x.count > 256 || i != last+1 || entries[last].kind != lzHead {
					return nil, f.ErrCorrupt
				}
			} else if big && i == last+1 {
				return nil, f.ErrCorrupt
			}
			continue
		}
		if x.kind > lzHead || int64(x.offset) >= unit {
			return nil, f.ErrCorrupt
		}
		pos := int64(i)*unit + int64(x.offset)
		if pos == size && x.kind == plainHead && i+1 == len(entries) && i > 0 {
			if !compact && x.block != 0 {
				return nil, f.ErrCorrupt
			}
			if compact && uint64(first)+total != uint64(x.block) {
				return nil, f.ErrCorrupt
			}
			break
		}
		if pos >= size || x.block == 0 {
			return nil, f.ErrCorrupt
		}
		if i == 0 {
			first = x.block
		}
		if uint64(first)+total != uint64(x.block) {
			return nil, f.ErrCorrupt
		}
		total += uint64(storedBlocks(entries, i))
		heads = append(heads, i)
		last = i
	}
	if total != uint64(blocks) || len(heads) > 32768 {
		return nil, f.ErrCorrupt
	}
	next := len(entries)
	for i := len(entries) - 1; i >= 0; i-- {
		x := entries[i]
		if x.kind != continuation {
			next = i
			continue
		}
		if x.forward > 0 && next-i != int(x.forward) {
			return nil, f.ErrCorrupt
		}
	}
	return heads, nil
}

func (d *disk) compressed(ctx context.Context, n *inode) error {
	if d.flags&1 == 0 || d.unit != 4096 || n.kind != regular || n.size == 0 || n.start == 0 {
		n.unsupported = true
		return nil
	}
	at := round(n.end, 8)
	b, e := d.exact(ctx, at, 8)
	if e != nil {
		return e
	}
	advice := u16(b[4:])
	big := advice&2 != 0
	algorithm := b[6]
	if !allZero(b[:4]) || b[7] != 0 || algorithm > algZstd || d.compression.algorithms&(1<<algorithm) == 0 ||
		advice&^uint16(7) != 0 || n.layout == 1 && advice&^uint16(2) != 0 ||
		n.layout == 3 && (advice&4 != 0) != big || big && d.flags&2 == 0 {
		n.unsupported = true
		return nil
	}
	count := (n.size-1)/d.unit + 1
	if count > 1<<18 {
		return f.ErrBudget
	}
	entries := make([]zentry, count)
	if e = d.index(ctx, n, at+8, entries, advice&1 != 0, big); e != nil {
		return e
	}
	heads, e := validateHeads(entries, n.size, d.unit, n.start, n.layout == 3, big)
	if e != nil {
		return e
	}
	start := func(i int) int64 { return int64(i)*d.unit + int64(entries[i].offset) }
	for k, i := range heads {
		if e := ctx.Err(); e != nil {
			return e
		}
		next := n.size
		if k+1 < len(heads) {
			next = start(heads[k+1])
		}
		x := entries[i]
		span := f.Span{Offset: start(i), Length: next - start(i)}
		physical := int64(x.block) * d.unit
		blocks := storedBlocks(entries, i)
		stored := int64(blocks) * d.unit
		if !span.Valid() || stored > f.MaxUnitBytes || physical > d.size-stored || algorithm == algLZ4 && blocks > uint32(d.compression.lz4Blocks) {
			return f.ErrCorrupt
		}
		r := f.Run{Span: span}
		if x.kind == plainHead {
			if r.Length > d.unit {
				return f.ErrCorrupt
			}
			r.State = f.Data
			r.Member = d.m.ID
			r.Physical = physical
		} else {
			if span.Length > f.MaxUnitBytes {
				return f.ErrBudget
			}
			r.State = f.Decoded
			u := &f.Unit{Codec: "lz4", Inputs: []f.EncodedRange{{Member: d.m.ID, Physical: physical, Length: stored}}, DecodedSize: r.Length, PrefixAlign: d.unit}
			switch algorithm {
			case algDeflate:
				u.Codec = "deflate"
			case algZstd:
				u.Codec = "zstd"
				u.MaxWindow = d.compression.zstdWindow
			}
			r.Unit = u
		}
		n.runs = append(n.runs, r)
		n.claims = append(n.claims, u.Claim{Member: d.m.ID, Span: f.Span{Offset: physical, Length: stored}})
	}
	return nil
}
