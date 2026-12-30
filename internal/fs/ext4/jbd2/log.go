// Package jbd2 indexes checksum-v3 transactions in internal and external
// journals. It is read-only and never replays into an on-disk filesystem.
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
	"github.com/zorrozou/dre/pkg/history"
)

const magic = 0xc03b3998

var be = binary.BigEndian
var table = crc32.MakeTable(crc32.Castagnoli)
var ErrOwner = errors.New("external journal filesystem identity mismatch")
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
	Sequence                 uint32
	Start, Commit, LogBlocks uint32
	Blocks                   []Reference
	Revoked                  []uint64
}
type Index struct {
	Transactions []Transaction // newest to oldest
	Rejected     int
	Unreadable   int
	Barrier      string
	Head         uint32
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
	gaps                        *gapSurvey
	ctx                         context.Context
	view                        f.View
	block                       int64
	first, last, seed, sequence uint32
	wide                        bool
	size                        uint64
	uuid                        []byte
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
		if l.gaps != nil {
			l.gaps.missing(i)
		}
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
				// Linux internal logs can emit an all-zero optional UUID.
				// An explicit foreign identity must not become an owned block.
				if i > len(b)-20 || !bytes.Equal(b[i:i+16], l.uuid) && !bytes.Equal(b[i:i+16], make([]byte, 16)) {
					return r, f.ErrCorrupt
				}
				i += 16
			}
			if i > len(b)-4 || r.end == pos {
				return r, f.ErrCorrupt
			}
			data, e := l.read(r.end)
			if e != nil {
				return r, e
			}
			if sum(tagSeed, data) != want || flags&1 != 0 && get(data, 0) != 0 || flags&1 == 0 && get(data, 0) == magic {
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
	if g.bad || len(g.records) == 0 {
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
	tx.Commit = commit.pos
	tx.LogBlocks = uint32(len(g.records))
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
			tx.LogBlocks++
		}
		tx.Revoked = append(tx.Revoked, r.revoked...)
		at = r.pos
	}
	for _, b := range tx.Revoked {
		if seen[b] {
			return tx, false
		}
		seen[b] = true
	}
	tx.Start = at
	return tx, true
}

// Scan accepts an internal journal with no pending recovery. Transaction age
// uses modular subtraction bounded by the ring, including sequence wrap.
func Scan(ctx context.Context, v f.View, uuid []byte, blockSize int64, deviceBlocks uint64) (Index, error) {
	return scan(ctx, v, uuid, nil, blockSize, deviceBlocks, nil, false)
}

func ownerOK(owner, uuid []byte) bool {
	return len(owner) == 16 && !bytes.Equal(owner, make([]byte, 16)) && !bytes.Equal(owner, uuid)
}

// The external ext superblock occupies 1024 bytes starting at byte
// 1024. The journal header begins in the next filesystem block.
func logHeader(owner []byte, bs int64) uint32 {
	if owner == nil {
		return 0
	}
	if bs == 1024 {
		return 2
	}
	return 1
}

// ScanExternal validates a single registered filesystem on a journal device.
// Addresses in s_first and descriptor locations are relative to the entire
// companion device, including the ext header before the JBD2 header.
func ScanExternal(ctx context.Context, v f.View, uuid, owner []byte, blockSize int64, deviceBlocks uint64) (Index, error) {
	if !ownerOK(owner, uuid) {
		return Index{}, ErrOwner
	}
	return scan(ctx, v, uuid, owner, blockSize, deviceBlocks, nil, false)
}

func scan(ctx context.Context, v f.View, uuid, owner []byte, blockSize int64, deviceBlocks uint64, open *Uncommitted, retained bool) (Index, error) {
	var idx Index
	if v == nil || len(uuid) != 16 || blockSize < 1024 || blockSize > 65536 || deviceBlocks == 0 {
		return idx, f.ErrRange
	}
	l := log{ctx: ctx, view: v, block: blockSize, size: deviceBlocks, uuid: uuid}
	header := logHeader(owner, blockSize)
	s, e := l.read(header)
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
	if owner != nil {
		if l.first != header+1 || int64(l.last)*blockSize != v.Descriptor().Read.Length {
			return idx, f.ErrCorrupt
		}
		if get(s, 64) != 1 || !bytes.Equal(owner, s[256:272]) {
			return idx, ErrOwner
		}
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
	idx.Head = get(s, 88)
	if idx.Head != 0 && (idx.Head < l.first || idx.Head >= l.last) {
		return idx, f.ErrCorrupt
	}
	if retained && owner == nil && open == nil && idx.Head != 0 {
		l.gaps = &gapSurvey{pages: make([]gapPage, l.last)}
	}
	groups := map[uint32]*group{}
	var order []uint32
	// Limit amplified reads on corrupt rings. Each valid data block is tagged once.
	inspected := uint64(0)
	for i := l.first; i < l.last; i++ {
		b, e := l.read(i)
		if l.gaps != nil && errors.Is(e, f.ErrGap) {
			continue
		}
		if e != nil {
			return idx, e
		}
		if get(b, 0) != magic {
			if l.gaps != nil && get(b, 0) == 0 && bytes.Equal(b, emptyJournalBlock[:len(b)]) {
				l.gaps.pages[i].zero = true
			}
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
		if errors.Is(e, f.ErrCorrupt) || l.gaps != nil && errors.Is(e, f.ErrGap) {
			g.bad = true
			continue
		}
		if e != nil {
			return idx, e
		}
		if l.gaps != nil && r.kind == 2 {
			l.gaps.pages[i].commit = true
			l.gaps.pages[i].sequence = id
		}
		g.records = append(g.records, r)
	}
	sort.Slice(order, func(i, j int) bool { return l.sequence-order[i] < l.sequence-order[j] })
	if open != nil {
		tail, err := l.uncommitted(s, groups, order)
		if err != nil {
			return Index{}, err
		}
		*open = tail
		return Index{}, nil
	}
	// Check sequence and physical placement independently. With an older
	// superblock lacking s_head, only a near-current commit can seed this
	// search. An intact later prefix survives a break further back.
	var ring history.Ring
	var pending []Transaction
	for i, id := range order {
		if e := ctx.Err(); e != nil {
			return Index{}, e
		}
		if i > 0 && order[i-1]-id != 1 {
			idx.Barrier = "missing transaction sequence"
			break
		}
		tx, ok := assemble(id, groups[id])
		if !ok {
			idx.Barrier = "invalid or incomplete transaction"
			break
		}
		if i == 0 {
			next := idx.Head
			if next == 0 {
				if l.sequence-id > 2 {
					idx.Barrier = "unanchored journal tail"
					break
				}
				next = l.next(tx.Commit)
			}
			ring, e = history.NewRing(uint64(l.first), uint64(l.last), uint64(next))
			if e != nil {
				return Index{}, e
			}
		}
		if uint64(l.next(tx.Commit)) != ring.Head() {
			idx.Barrier = "commit does not meet the next record or journal head"
			break
		}
		ring, e = ring.Prepend(uint64(tx.Start), uint64(tx.LogBlocks))
		if e != nil {
			idx.Barrier = "journal record gap or overlap"
			break
		}
		// A lone commit could belong to a lost descriptor. Admit it as empty
		// only when an intact older transaction proves physical adjacency too.
		if tx.LogBlocks == 1 {
			if i == 0 && idx.Head == 0 {
				idx.Barrier = "unanchored standalone commit"
				break
			}
			pending = append(pending, tx)
			continue
		}
		idx.Transactions = append(idx.Transactions, pending...)
		pending = nil
		idx.Transactions = append(idx.Transactions, tx)
	}
	if len(pending) > 0 && idx.Barrier == "" {
		idx.Barrier = "unconfirmed standalone commit"
	}
	if idx.Barrier != "" {
		idx.Rejected++
	}
	if l.gaps != nil && l.gaps.count != 0 {
		return l.gaps.retain(&l, idx)
	}
	return idx, nil
}
