package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const pgBlock = 8192
const PGHeapMagic = "\x00\x20\x04\x20" // pd_special, pd_pagesize_version

// Interoperable page checksum for the 8 KiB little-endian layout. Pairs
// contain the protocol's even and odd lane seeds, high half first.
// https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/storage/checksum_impl.h
func pgPageSum(b []byte) uint32 {
	starts := [...]uint64{
		0x5b1f36e9b8525960, 0x02ab50aa1de66d2a, 0x79ff467a9bb9f8a3, 0x217e7cd283e13d2c,
		0xf8d4474fe39eb970, 0x42c6ae16993216fa, 0x7b093b5d98daff3c, 0xf718902a0b1c9cdb,
		0xe58f764b187636bc, 0x5d7b3bb1e73de7de, 0x92bec979cca6c0b2, 0x304a097985aa43d4,
		0x783125bb6ca8eaa2, 0xe407eac64b5cfc3e, 0x9fbf8c7615ca20be, 0xf2ca9fd3959bd756,
	}
	var acc [32]uint32
	for i, pair := range starts {
		acc[2*i] = uint32(pair >> 32)
		acc[2*i+1] = uint32(pair)
	}
	mix := func(x uint32) uint32 { return x*16777619 ^ (x >> 17) }
	for pos := 0; pos < pgBlock; pos += 4 {
		word := le.Uint32(b[pos:])
		if pos == 8 {
			word &= 0xffff0000
		}
		lane := pos / 4 % len(acc)
		acc[lane] = mix(acc[lane] ^ word)
	}
	var v uint32
	for _, s := range acc {
		v ^= mix(mix(s))
	}
	return v
}

// The checksum needs a relation-relative block number, never a sector
// number or a location guessed from the physical scan. A current tuple
// can supply that number through a self-referencing line pointer.
type pgRows struct {
	self   map[uint32]struct{}
	normal int
}

func pgHeapRows(b []byte) (pgRows, bool) {
	var bad pgRows
	if len(b) != pgBlock || string(b[16:20]) != PGHeapMagic || le.Uint16(b[10:]) & ^uint16(7) != 0 {
		return bad, false
	}
	lower, upper := int(le.Uint16(b[12:])), int(le.Uint16(b[14:]))
	if lower < 28 || lower > upper || upper > pgBlock || lower%4 != 0 || upper%8 != 0 {
		return bad, false
	}
	count := (lower - 24) / 4
	if count > (pgBlock-24)/(24+4) {
		return bad, false
	}
	rows := pgRows{self: make(map[uint32]struct{})}
	var occupied [pgBlock / 8]bool
	item := func(i int) uint32 { return le.Uint32(b[24+4*(i-1):]) }
	for i := 1; i <= count; i++ {
		w := item(i)
		off, n := int(w&0x7fff), int(w>>17)
		switch (w >> 15) & 3 {
		case 0, 3: // unused or dead; no stored tuple for heap
			if n != 0 || off != 0 {
				return bad, false
			}
			continue
		case 2:
			if n != 0 || off < 1 || off > count || off == i || (item(off)>>15)&3 != 1 {
				return bad, false
			}
			continue
		}
		if n < 24 || off < upper || off%8 != 0 || n > pgBlock-off {
			return bad, false
		}
		for cell := off / 8; cell < (off+n+7)/8; cell++ {
			if occupied[cell] {
				return bad, false
			}
			occupied[cell] = true
		}
		t := b[off : off+n]
		natts := int(le.Uint16(t[18:]) & 0x7ff)
		mask := le.Uint16(t[20:])
		if natts > 1600 || int(t[22]) > n {
			return bad, false
		}
		size := 23
		if mask&1 != 0 {
			size += (natts + 7) / 8
		}
		if mask&8 != 0 {
			size += 4
		}
		if (size+7)&^7 != int(t[22]) {
			return bad, false
		}
		rows.normal++
		block := uint32(le.Uint16(t[12:]))<<16 | uint32(le.Uint16(t[14:]))
		if block != 0xffffffff && int(le.Uint16(t[16:])) == i {
			rows.self[block] = struct{}{}
		}
	}
	return rows, rows.normal > 0
}

// PGHeap exports a single validated page. Neighbouring pages may belong
// to different relations. A page does not prove that any row is visible.
func PGHeap(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "pgheap")
	if e != nil {
		return nil, e
	}
	head, ok, e := s.read(0, 24)
	if e != nil || !ok || string(head[16:20]) != PGHeapMagic {
		return nil, e
	}
	b, ok, e := s.read(0, pgBlock)
	if e != nil {
		return nil, e
	}
	if !ok {
		if s.limit < pgBlock {
			return s.short(24)
		}
		return s.result(24, "unbounded", "incomplete PostgreSQL page; layout could not be checked")
	}
	rows, ok := pgHeapRows(b)
	if !ok {
		return s.result(24, "failed", "inconsistent PostgreSQL heap page or no normal tuples")
	}
	want := le.Uint16(b[8:])
	if want == 0 {
		return s.result(pgBlock, "structured", "PostgreSQL heap layout without a stored checksum; no table or visibility inference")
	}
	if len(rows.self) == 0 {
		return s.result(24, "unbounded", "no PostgreSQL heap block witness for stored checksum")
	}
	base := pgPageSum(b)
	hits := 0
	for id := range rows.self {
		if uint16((base^id)%65535+1) == want {
			hits++
		}
	}
	if hits == 0 {
		return s.result(24, "failed", "PostgreSQL heap checksum disagrees with candidate block numbers")
	}
	if hits > 1 {
		return s.result(24, "unbounded", "multiple PostgreSQL heap block numbers match the checksum")
	}
	return s.result(pgBlock, "passed", "PostgreSQL heap structure and page checksum agree with one tuple block number; row visibility unknown")
}
