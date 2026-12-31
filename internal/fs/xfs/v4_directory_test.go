package xfs

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

// A compact, hand-assembled directory. Its one stale leaf has no
// address. No bytes between the free prefix and tag are needed.
func dirV4Example(ft bool) (*disk, []byte) {
	d := &disk{geometry: geometry{v4: true, ftype: ft, block: 4096, blocks: 1024, agblocks: 1024, ags: 1, agbits: 10, inodeSize: 256, inopb: 16, inobits: 4, dirBlock: 512}}
	b := make([]byte, 512)
	copy(b, "XD2B")
	be.PutUint16(b[4:], 96)
	be.PutUint16(b[6:], 368)
	be.PutUint16(b[96:], 0xffff)
	be.PutUint16(b[98:], 368)
	be.PutUint16(b[462:], 96)
	be.PutUint32(b[504:], 5)
	be.PutUint32(b[508:], 1)
	type item struct {
		pos, n int
		num    uint64
		kind   byte
		name   string
	}
	rows := []item{{16, 16, 133, 2, "."}, {32, 16, 128, 2, ".."}, {48, 24, 134, 1, "live-one"}, {72, 24, 138, 1, "live-two"}, {0, 0, 0, 0, "old-three"}}
	sort.Slice(rows, func(i, j int) bool { return directoryHash(rows[i].name) < directoryHash(rows[j].name) })
	for i, row := range rows {
		at := row.pos
		be.PutUint32(b[464+i*8:], directoryHash(row.name))
		be.PutUint32(b[468+i*8:], uint32(at/8))
		if at == 0 {
			continue
		}
		be.PutUint64(b[at:], row.num)
		b[at+8] = byte(len(row.name))
		copy(b[at+9:], row.name)
		if ft {
			b[at+9+len(row.name)] = row.kind
		}
		be.PutUint16(b[at+row.n-2:], uint16(at))
	}
	return d, b
}

func v4DirBuffer(t *testing.T, b []byte, lo, hi int) *history.Buffer {
	t.Helper()
	stamp := history.Stamp{Timeline: "test", Order: 1}
	var parts []history.Patch
	if lo > 0 {
		parts = append(parts, history.Patch{At: stamp, Data: b[:lo]})
	}
	if hi < len(b) {
		parts = append(parts, history.Patch{At: stamp, Offset: int64(hi), Data: b[hi:]})
	}
	v, err := history.NewBuffer(context.Background(), stamp, int64(len(b)), parts)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestV4DirectoryLogCoverage(t *testing.T) {
	ctx := context.Background()
	for _, ft := range []bool{false, true} {
		d, b := dirV4Example(ft)
		buf := v4DirBuffer(t, b, 100, 462)
		raw := bytes.Clone(b)
		for i := 100; i < 462; i++ {
			raw[i] = 0xb1
		}
		for _, v := range [][]byte{nil, raw} {
			page, e := d.parseV4Directory(ctx, buf, v, 133, 128)
			if e != nil || len(page.rows) != 2 || page.rows[0].name != "live-one" || page.rows[1].slot != 9 ||
				len(page.unused) != 1 || page.unused[0] != (region{96, 464}) {
				t.Fatal(page, e)
			}
		}
		for i := range b {
			if i >= 100 && i < 462 {
				continue
			}
			gaps := v4DirBuffer(t, b, i, i+1)
			if _, e := d.parseV4Directory(ctx, gaps, b, 133, 128); !errors.Is(e, f.ErrGap) {
				t.Fatalf("disk fill at %d: %v", i, e)
			}
			cold := bytes.Clone(b)
			cold[i] ^= 1
			if _, e := d.parseV4Directory(ctx, buf, cold, 133, 128); !errors.Is(e, f.ErrCorrupt) {
				t.Fatalf("mismatch accepted at %d: %v", i, e)
			}
		}
		canceled, stop := context.WithCancel(ctx)
		stop()
		if _, e := d.parseV4Directory(canceled, buf, b, 133, 128); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	t.Log("XF07t model 2 300 300")
}

func TestV4DirectoryConflicts(t *testing.T) {
	d, b := dirV4Example(true)
	rejected := func(b []byte) {
		t.Helper()
		if _, e := d.parseV4Directory(context.Background(), v4DirBuffer(t, b, 0, 0), nil, 133, 128); e == nil {
			t.Fatal("invalid directory")
		}
	}
	for _, at := range []int{0, 4, 6, 8, 12, 23, 24, 25, 26, 31, 39, 42, 43, 47, 56, 57, 65, 71, 80, 81, 89, 95, 96, 98, 99, 462, 463, 468, 476, 484, 492, 500, 504, 507, 508, 511} {
		m := bytes.Clone(b)
		m[at] ^= 0x40
		rejected(m)
	}
	for _, v := range []uint64{0, 128, 133, 16384} {
		m := bytes.Clone(b)
		be.PutUint64(m[48:], v)
		rejected(m)
	}
	for _, name := range []string{"live-one", "bad/path", "bad\x00name"} {
		m := bytes.Clone(b)
		copy(m[81:], name)
		for i := 464; i < 504; i += 8 {
			if u32(m, i+4) == 9 {
				be.PutUint32(m[i:], directoryHash(name))
			}
		}
		rejected(m)
	}
	// Correctly sized but disjoint adjacent gaps must have been merged.
	m := bytes.Clone(b)
	be.PutUint16(m[98:], 16)
	be.PutUint16(m[110:], 96)
	be.PutUint16(m[112:], 0xffff)
	be.PutUint16(m[114:], 352)
	be.PutUint16(m[462:], 112)
	be.PutUint16(m[4:], 112)
	be.PutUint16(m[6:], 352)
	be.PutUint16(m[8:], 96)
	be.PutUint16(m[10:], 16)
	rejected(m)
}

func TestV4DirectoryBestFreeTies(t *testing.T) {
	free := []region{{48, 72}, {96, 120}, {144, 192}, {240, 264}, {280, 296}}
	for _, c := range []struct {
		a, b, c int
		ok      bool
	}{
		{2, 0, 1, true}, {2, 1, 3, true}, {2, 3, 0, true}, {2, 1, 1, false}, {0, 2, 3, false}, {0, 1, 3, false}, {2, 3, 4, false},
	} {
		h := make([]byte, 16)
		for i, j := range []int{c.a, c.b, c.c} {
			be.PutUint16(h[4+i*4:], uint16(free[j].first))
			be.PutUint16(h[6+i*4:], uint16(free[j].end-free[j].first))
		}
		if v4BestFree(h, free) != c.ok {
			t.Fatal(c)
		}
	}
}

func TestV4DirectoryRetirement(t *testing.T) {
	const start = 1 << 32
	kept := inode{number: 145, gen: 7, lsn: start + 2, mode: regular, links: 1, format: extents, count: 1, body: make([]byte, 16), size: 241}
	cut := kept
	cut.links = 0
	cut.lsn = start + 4
	gone := inode{number: 145, gen: 8, lsn: start + 5, mode: 0, format: extents}
	chain := []inode{gone, cut, kept}
	valid := func(h []inode) bool {
		generation, ok := v4RetiredGeneration(145, start+3, start+4, start+6, h)
		if ok && generation != 7 {
			t.Fatal(generation)
		}
		return ok
	}
	if !valid(chain) || valid(chain[:2]) {
		t.Fatal("retirement")
	}
	cases := []func([]inode){
		func(h []inode) { h[1].links++ },
		func(h []inode) { h[2].links++ },
		func(h []inode) { h[0].links++ },
		func(h []inode) { h[1].number++ },
		func(h []inode) { h[2].number++ },
		func(h []inode) { h[0].number++ },
		func(h []inode) { h[1].gen++ },
		func(h []inode) { h[2].gen++ },
		func(h []inode) { h[0].gen++ },
		func(h []inode) { h[1].lsn-- },
		func(h []inode) { h[2].lsn += 2 },
		func(h []inode) { h[0].lsn-- },
		func(h []inode) { h[0].lsn++ },
		func(h []inode) { h[2].lsn -= start },
		func(h []inode) { h[0].gen = 0; h[1].gen = ^uint32(0); h[2].gen = h[1].gen },
		func(h []inode) { h[1].size++ },
		func(h []inode) { h[2].count++ },
		func(h []inode) { h[0].mode = regular },
		func(h []inode) { h[1].mode = directory },
		func(h []inode) { h[2].mode = directory },
		func(h []inode) { h[2].body = bytes.Repeat([]byte{1}, 16) },
		func(h []inode) { h[1].body = nil; h[2].body = nil },
	}
	for i, edit := range cases {
		h := append([]inode(nil), chain...)
		edit(h)
		if valid(h) {
			t.Fatal(i)
		}
	}
	hash := directoryHash("prior")
	mk := func(n int, stale bool) v4Directory {
		return v4Directory{leaves: map[uint32]int{hash: n}, stale: map[uint32]bool{hash: stale}}
	}
	for _, old := range []bool{false, true} {
		for _, now := range []bool{false, true} {
			for a := 0; a <= 2; a++ {
				for b := 0; b <= 2; b++ {
					if mk(b, now).lost(mk(a, old), "prior") != (!old && now && a == 1 && b == 1) {
						t.Fatal(a, b, old, now)
					}
				}
			}
		}
	}
}
