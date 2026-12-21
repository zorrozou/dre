// Package jbd2 indexes checksum-v3 transactions retained in a clean internal
// journal. It is a historical reader only. It never replays into a filesystem.
package jbd2

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const magic = 0xc03b3998

var be = binary.BigEndian
var table = crc32.MakeTable(crc32.Castagnoli)
var ErrUnsupported = errors.New("unsupported or active journal")

func get(b []byte, off int) uint32     { return be.Uint32(b[off:]) }
func sum(seed uint32, b []byte) uint32 { return ^crc32.Update(^seed, table, b) }
func checked(b []byte, field int, seed uint32) bool {
	c := sum(seed, b[:field])
	c = sum(c, []byte{0, 0, 0, 0})
	c = sum(c, b[field+4:])
	return c == get(b, field)
}

// Reference maps a filesystem block to its pre-delete journal copy.
type Reference struct {
	Target   uint64
	LogBlock uint32
	Escaped  bool
}
type Transaction struct {
	Sequence uint32
	Blocks   []Reference
	Revoked  []uint64
}
type Index struct {
	Transactions []Transaction // newest to oldest
	Rejected     int
}
type record struct {
	pos, end, kind uint32
	blocks         []Reference
	revoked        []uint64
}
type group struct {
	records []record
	bad     bool
}
type log struct {
	ctx                         context.Context
	view                        f.View
	block                       int64
	first, last, seed, sequence uint32
	wide                        bool
	size                        uint64
}

func (l *log) next(i uint32) uint32 {
	if i+1 == l.last {
		return l.first
	}
	return i + 1
}
func (l *log) read(i uint32) ([]byte, error) {
	b, ok, e := f.Exact(l.ctx, l.view, int64(i)*l.block, l.block)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}
func (l *log) record(b []byte, pos uint32) (record, error) {
	r := record{pos: pos, end: l.next(pos), kind: get(b, 4)}
	if r.kind == 2 {
		if !checked(b, 16, l.seed) {
			return r, f.ErrCorrupt
		}
		return r, nil
	}
	if !checked(b, len(b)-4, l.seed) {
		return r, f.ErrCorrupt
	}
	switch r.kind {
	case 1:
		tagSeed := sum(l.seed, b[8:12])
		for i := 12; i+16 <= len(b)-4; {
			block := uint64(get(b, i)) | uint64(get(b, i+8))<<32
			flags := get(b, i+4)
			if block >= l.size || !l.wide && block > math.MaxUint32 || flags&^uint32(11) != 0 {
				return r, f.ErrCorrupt
			}
			want := get(b, i+12)
			i += 16
			if flags&2 == 0 {
				i += 16
			}
			if i > len(b)-4 || r.end == pos {
				return r, f.ErrCorrupt
			}
			data, e := l.read(r.end)
			if e != nil {
				return r, e
			}
			if sum(tagSeed, data) != want {
				return r, f.ErrCorrupt
			}
			r.blocks = append(r.blocks, Reference{Target: block, LogBlock: r.end, Escaped: flags&1 != 0})
			r.end = l.next(r.end)
			if flags&8 != 0 {
				return r, nil
			}
		}
	case 5:
		n := int(get(b, 12))
		width := 4
		if l.wide {
			width = 8
		}
		if n < 16 || n > len(b)-4 || (n-16)%width != 0 {
			return r, f.ErrCorrupt
		}
		for i := 16; i < n; i += width {
			block := uint64(get(b, i))
			if l.wide {
				block = be.Uint64(b[i:])
			}
			if block >= l.size {
				return r, f.ErrCorrupt
			}
			r.revoked = append(r.revoked, block)
		}
		return r, nil
	}
	return r, f.ErrCorrupt
}

// assemble walks backwards from exactly one commit. Gaps, extra descriptors,
// duplicate tags and incomplete reused portions of the ring are not trusted.
func assemble(id uint32, g *group) (Transaction, bool) {
	tx := Transaction{Sequence: id}
	if g.bad || len(g.records) < 2 {
		return tx, false
	}
	var commit *record
	before := map[uint32]record{}
	for i, r := range g.records {
		if r.kind == 2 {
			if commit != nil {
				return tx, false
			}
			commit = &g.records[i]
		} else {
			if _, exists := before[r.end]; exists {
				return tx, false
			}
			before[r.end] = r
		}
	}
	if commit == nil {
		return tx, false
	}
	at := commit.pos
	seen := map[uint64]bool{}
	for len(before) > 0 {
		r, ok := before[at]
		if !ok {
			return tx, false
		}
		delete(before, at)
		for _, ref := range r.blocks {
			if seen[ref.Target] {
				return tx, false
			}
			seen[ref.Target] = true
			tx.Blocks = append(tx.Blocks, ref)
		}
		tx.Revoked = append(tx.Revoked, r.revoked...)
		at = r.pos
	}
	return tx, true
}

// Scan accepts an internal journal with no pending recovery. Transaction age
// uses modular subtraction bounded by the ring, including sequence wrap.
func Scan(ctx context.Context, v f.View, uuid []byte, blockSize int64, deviceBlocks uint64) (Index, error) {
	var idx Index
	if len(uuid) != 16 || blockSize < 1024 || blockSize > 65536 || deviceBlocks == 0 {
		return idx, f.ErrRange
	}
	l := log{ctx: ctx, view: v, block: blockSize, size: deviceBlocks}
	s, e := l.read(0)
	if e != nil {
		return idx, e
	}
	if get(s, 0) != magic || get(s, 4) != 4 || int64(get(s, 12)) != blockSize || !bytes.Equal(s[48:64], uuid) {
		return idx, f.ErrCorrupt
	}
	l.last, l.first, l.sequence = get(s, 16), get(s, 20), get(s, 24)
	flags := get(s, 40)
	if l.first == 0 || l.last <= l.first || int64(l.last) > v.Descriptor().Read.Length/blockSize {
		return idx, f.ErrCorrupt
	}
	if get(s, 28) != 0 || get(s, 32) != 0 || get(s, 36) != 0 || get(s, 44) != 0 || l.last > 131072 {
		return idx, ErrUnsupported
	}
	if flags == 0 && l.sequence == 1 {
		return idx, nil
	}
	if flags&16 == 0 || flags&^uint32(19) != 0 || s[80] != 4 {
		return idx, ErrUnsupported
	}
	if !checked(s[:1024], 252, math.MaxUint32) {
		return idx, f.ErrCorrupt
	}
	l.seed = sum(math.MaxUint32, uuid)
	l.wide = flags&2 != 0
	groups := map[uint32]*group{}
	var order []uint32
	// Limit amplified reads on corrupt rings. Each valid data block is tagged once.
	inspected := uint64(0)
	for i := l.first; i < l.last; i++ {
		b, e := l.read(i)
		if e != nil {
			return idx, e
		}
		if get(b, 0) != magic {
			continue
		}
		id := get(b, 8)
		age := l.sequence - id
		if age == 0 || age > l.last+1 {
			continue
		}
		if groups[id] == nil {
			groups[id] = &group{}
			order = append(order, id)
		}
		g := groups[id]
		r, e := l.record(b, i)
		inspected += uint64(len(r.blocks) + len(r.revoked))
		if inspected > uint64(l.last)*4 {
			return idx, f.ErrBudget
		}
		if errors.Is(e, f.ErrCorrupt) {
			g.bad = true
			continue
		}
		if e != nil {
			return idx, e
		}
		g.records = append(g.records, r)
	}
	sort.Slice(order, func(i, j int) bool { return l.sequence-order[i] < l.sequence-order[j] })
	// A broken or missing transaction is a barrier. Never speculate across it.
	for i, id := range order {
		if i > 0 && order[i-1]-id != 1 {
			idx.Rejected++
			break
		}
		tx, ok := assemble(id, groups[id])
		if !ok {
			idx.Rejected++
			break
		}
		idx.Transactions = append(idx.Transactions, tx)
	}
	return idx, nil
}
